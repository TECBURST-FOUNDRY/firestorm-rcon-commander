// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// In-memory users, roles, bindings, invites, audit and first-run setup of mock mode (docs/api.md). The state is kept in
// localStorage, so a second tab (a fresh session) can accept an invite and log in as the invitee.
import { ApiError } from '../api/transport'
import type { AccessCheck, AdminUser, AuditEntry, Binding, CatalogueEntry, Role, Scope } from '../api/types'
import { checkNewPassword } from '../lib/rules'

/** An array result that carries the number of all matches (X-Total-Count). */
export class PagedResult {
  constructor(
    readonly items: unknown[],
    readonly total: number,
  ) {}
}

export const NO_MATCH = Symbol('no match')

const c = (permission: string, group: string, global = false, requires = ''): CatalogueEntry => ({
  permission,
  group,
  global,
  requires,
})
export const CATALOGUE: CatalogueEntry[] = [
  c('players.view_identifiers', 'players'),
  c('players.kick', 'players'),
  c('players.ban', 'players'),
  c('players.mute', 'players'),
  c('players.message', 'players'),
  c('players.manage', 'players'),
  c('log.view', 'chat_log'),
  c('chat.send', 'chat_log'),
  c('console.run', 'chat_log', false, 'players.view_identifiers'),
  c('servers.view', 'map_server'),
  c('map.manage', 'map_server'),
  c('server.runtime', 'map_server'),
  c('server.update', 'map_server'),
  c('server.settings', 'map_server'),
  c('servers.create', 'map_server', true),
  c('servers.delete', 'map_server', true),
  c('servers.connection', 'map_server', true),
  c('servers.update_command', 'map_server', true),
  c('servers.tags', 'map_server', true),
  c('bans.view', 'bans'),
  c('bans.lift', 'bans'),
  c('history.view', 'history_audit'),
  c('audit.view', 'history_audit'),
  c('users.manage', 'admin', true),
  c('rbac.manage', 'admin', true),
  c('auth.manage', 'admin', true),
  c('settings.manage', 'admin', true),
]
const isGlobal = (p: string) => !!CATALOGUE.find((e) => e.permission === p)?.global
const known = (p: string) => CATALOGUE.some((e) => e.permission === p)
export const SCOPABLE = CATALOGUE.filter((e) => !e.global).map((e) => e.permission)
export const GLOBALS = CATALOGUE.filter((e) => e.global).map((e) => e.permission)
const VIEWER = ['servers.view', 'log.view', 'history.view', 'bans.view']
const TEMPLATES: { id: string; name: string; permissions: string[] }[] = [
  { id: 'viewer', name: 'Viewer', permissions: VIEWER },
  {
    id: 'moderator',
    name: 'Moderator',
    permissions: [...VIEWER, 'players.kick', 'players.ban', 'players.mute', 'players.message', 'chat.send'],
  },
  { id: 'admin', name: 'Admin', permissions: SCOPABLE },
  { id: 'super_admin', name: 'Super admin', permissions: CATALOGUE.map((e) => e.permission) },
]
const BUILTIN = new Set(TEMPLATES.map((t) => t.id))
const inOrder = (perms: string[]) => CATALOGUE.map((e) => e.permission).filter((p) => perms.includes(p))

export const INVITE_TTL_MS = 7 * 24 * 3600 * 1000
/** The setup code of a fresh mock install (`?setup=1`). */
export const MOCK_SETUP_CODE = 'MOCK1-MOCK2-MOCK3-MOCK4'

interface MUser {
  id: string
  username: string
  displayName: string
  password: string | null
  disabled: boolean
  createdAt: string
  lastLoginAt: string | null
  provider?: string
  ext?: string
  groups?: string[]
}
/** a binding of a user (userId) or of a provider group / Discord role (subject, userId '') */
interface MBinding {
  id: number
  userId: string
  roleId: string
  scope: Scope
  subject?: string
}
interface MProvider {
  id: string
  kind: 'oidc' | 'discord'
  name: string
  enabled: boolean
  issuer?: string
  clientId: string
  secretSet: boolean
  scopes?: string[]
  groupClaim?: string
  domains?: string[]
  guildId?: string
}
/** what the configuration file owns (mock mode: seeded, the objects exist in the lists above) */
interface MManaged {
  roles: string[]
  bindings: number[]
  providers: string[]
}
interface MRole {
  id: string
  name: string
  permissions: string[]
}
interface MInvite {
  token: string
  userId: string
  createdBy: string
  createdAt: string
  expiresAt: string
  used: boolean
  revoked: boolean
}
interface State {
  req2fa: string[]
  users: MUser[]
  roles: MRole[]
  bindings: MBinding[]
  invites: MInvite[]
  audit: AuditEntry[]
  nextBinding: number
  nextAudit: number
  setup: boolean
  providers: MProvider[]
  localOff: boolean
  managed: MManaged
}
/** the public address the demo pretends to run at */
export const MOCK_PUBLIC_URL = 'https://panel.example.org'
export const MOCK_GUILD = '800000000000001'
const seedProviders = (): MProvider[] => [
  {
    id: 'keycloak',
    kind: 'oidc',
    name: 'Keycloak',
    enabled: true,
    issuer: 'https://id.example.org/realms/main',
    clientId: 'rcon-commander',
    secretSet: true,
    scopes: ['openid', 'profile', 'email'],
    groupClaim: 'groups',
    domains: [],
  },
  {
    id: 'discord',
    kind: 'discord',
    name: 'Discord',
    enabled: true,
    clientId: '1234567890123456',
    secretSet: true,
    guildId: MOCK_GUILD,
  },
]

export interface Srv {
  id: string
  name: string
  tags: string[]
}
export interface Grant {
  roleId: string
  bindingId: number
  perms: string[]
  scope: Scope
}

const KEY = 'panel.mock.rbac'
const iso = (t = Date.now()) => new Date(t).toISOString()
const rid = () =>
  Array.from(
    crypto.getRandomValues(new Uint8Array(32)),
    (b) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'[b % 64],
  ).join('')
const covers = (sc: Scope, s: Srv) =>
  sc.kind === 'all' || (sc.kind === 'servers' ? !!sc.servers?.includes(s.id) : s.tags.some((t) => sc.tags?.includes(t)))

export interface RbacDeps {
  servers: () => Srv[]
  moderatorTag: string
  /** removes identifier values from free text, like the backend's RedactLine */
  redact: (text: string) => string
  /** the configuration file owns the password-login switch */
  localLoginManaged?: () => boolean
}

export function createRbac(deps: RbacDeps) {
  const fresh = (): State => {
    const t = Date.now()
    const mk = (n: string, d: string): MUser => ({
      id: `u_${n}`,
      username: n,
      displayName: d,
      password: null,
      disabled: false,
      createdAt: iso(t - 30 * 86400000),
      lastLoginAt: null,
    })
    const st: State = {
      req2fa: [],
      users: [mk('admin', 'Admin'), mk('mod', 'Night moderator'), mk('viewer', 'Viewer')],
      roles: [],
      bindings: [
        { id: 1, userId: 'u_admin', roleId: 'super_admin', scope: { kind: 'all' } },
        { id: 2, userId: 'u_mod', roleId: 'moderator', scope: { kind: 'tags', tags: [deps.moderatorTag] } },
        { id: 3, userId: 'u_viewer', roleId: 'viewer', scope: { kind: 'all' } },
      ],
      invites: [],
      audit: [],
      nextBinding: 4,
      nextAudit: 1,
      setup: false,
      providers: seedProviders(),
      localOff: false,
      managed: { roles: [], bindings: [], providers: [] },
    }
    seedAudit(st, t)
    seedManaged(st)
    return st
  }
  /** a role, two bindings and a provider of the demo configuration file (separate objects: nothing else in the demo is locked) */
  function seedManaged(x: State) {
    x.roles.push({
      id: 'r_cfg_events',
      name: 'Event moderator',
      permissions: inOrder([...VIEWER, 'players.kick', 'players.mute']),
    })
    x.users.push({
      id: 'u_events',
      username: 'events',
      displayName: 'Event desk',
      password: rid(),
      disabled: false,
      createdAt: iso(Date.now() - 20 * 86400000),
      lastLoginAt: null,
    })
    const b1: MBinding = {
      id: x.nextBinding++,
      userId: 'u_events',
      roleId: 'r_cfg_events',
      scope: { kind: 'tags', tags: [deps.moderatorTag] },
    }
    const b2: MBinding = {
      id: x.nextBinding++,
      userId: '',
      subject: 'group:keycloak:event-mods',
      roleId: 'r_cfg_events',
      scope: { kind: 'tags', tags: [deps.moderatorTag] },
    }
    x.bindings.push(b1, b2)
    x.providers.push({
      id: 'authentik',
      kind: 'oidc',
      name: 'Authentik',
      enabled: false,
      issuer: 'https://auth.example.org/application/o/commander/',
      clientId: 'commander',
      secretSet: true,
      scopes: ['openid', 'profile', 'email'],
      groupClaim: 'groups',
      domains: [],
    })
    x.managed = { roles: ['r_cfg_events'], bindings: [b1.id, b2.id], providers: ['authentik'] }
  }
  function seedAudit(st: State, t: number) {
    const srv = deps.servers()
    const add = (min: number, actor: string, server: string, action: string, target: string, detail = '') =>
      st.audit.push({
        id: st.nextAudit++,
        ts: iso(t - min * 60000),
        actorId: `u_${actor}`,
        actor,
        serverId: server,
        action,
        target,
        detail,
      })
    const a = srv[0]?.id ?? '',
      b = srv[1]?.id ?? '',
      e = srv.find((s) => s.tags.includes(deps.moderatorTag))?.id ?? a
    add(600, 'admin', '', 'login', '203.0.113.9')
    add(560, 'admin', a, 'server.update', 'Home', 'servers.tags')
    add(300, 'mod', e, 'player.action', 'kick', '12')
    add(250, 'mod', e, 'ban.create', '7', 'server ')
    add(240, 'admin', b, 'console.run', 'kickban 198.51.100.23 cheating', '')
    add(200, 'admin', '', 'user.create', 'mod')
    add(120, 'admin', e, 'identifiers.open', 'history', '')
    add(90, 'mod', e, 'player.action', 'mute', '4')
    add(40, 'admin', '', 'role.create', 'Night moderator', 'r_demo')
    add(10, 'mod', e, 'ban.lift', '7', '')
  }
  let st: State = (() => {
    try {
      const raw = localStorage.getItem(KEY)
      if (raw) return JSON.parse(raw) as State
    } catch {
      /* none */
    }
    return fresh()
  })()
  // `?setup=1` starts a fresh install: no users, the setup page asks for MOCK_SETUP_CODE
  try {
    if (new URLSearchParams(location.search).get('setup') === '1') {
      st = { ...fresh(), users: [], bindings: [], audit: [], setup: true }
    }
  } catch {
    /* no location */
  }
  st.providers ??= seedProviders()
  if (!st.managed) {
    try {
      seedManaged(st)
    } catch {
      /* ignore */
    }
  }
  st.localOff ??= false
  st.req2fa ??= []
  const save = () => {
    try {
      localStorage.setItem(KEY, JSON.stringify(st))
    } catch {
      /* private mode */
    }
  }
  save()

  const role = (id: string): MRole | undefined =>
    TEMPLATES.find((t) => t.id === id) ?? st.roles.find((r) => r.id === id)
  const roleName = (id: string) => role(id)?.name ?? id
  const userById = (id: string) => st.users.find((u) => u.id === id)
  const byName = (n: string) => st.users.find((u) => u.username.toLowerCase() === n.toLowerCase())
  const isProv = (u: MUser) => !!u.provider && u.provider !== 'local'
  const bindingsOfUser = (u: MUser) =>
    st.bindings.filter((b) => b.userId === u.id || (!!b.subject && !!u.groups?.includes(b.subject)))
  const statusOf = (u: MUser) =>
    (u.disabled
      ? 'disabled'
      : isProv(u)
        ? bindingsOfUser(u).length
          ? 'active'
          : 'waiting'
        : u.password === null && u.id !== 'u_admin' && u.id !== 'u_mod' && u.id !== 'u_viewer'
          ? 'invited'
          : 'active') as AdminUser['status']
  const pending = (u: MUser) =>
    st.invites.find((i) => i.userId === u.id && !i.used && !i.revoked && Date.parse(i.expiresAt) > Date.now())

  function grantsOf(userId: string): Grant[] {
    const u = userById(userId)
    if (!u || u.disabled) return []
    return bindingsOfUser(u).flatMap((b) => {
      const r = role(b.roleId)
      return r ? [{ roleId: b.roleId, bindingId: b.id, perms: r.permissions, scope: b.scope }] : []
    })
  }
  const requires = (p: string) => CATALOGUE.find((e) => e.permission === p)?.requires ?? ''
  function can(userId: string, perm: string, s: Srv | null): boolean {
    const gs = grantsOf(userId)
    const req = requires(perm)
    if (req && !can(userId, req, s)) return false
    return gs.some(
      (g) => g.perms.includes(perm) && (isGlobal(perm) ? g.scope.kind === 'all' : !!s && covers(g.scope, s)),
    )
  }
  /** held on every server by a scope-all binding (a global permission: held at all) */
  const everywhere = (userId: string, perm: string): boolean => {
    const req = requires(perm)
    return (
      (!req || everywhere(userId, req)) &&
      grantsOf(userId).some((g) => g.perms.includes(perm) && g.scope.kind === 'all')
    )
  }
  /** held on at least one server (a global permission: held at all) */
  const anywhere = (userId: string, perm: string) =>
    isGlobal(perm)
      ? everywhere(userId, perm)
      : deps.servers().some((s) => can(userId, perm, s)) || everywhere(userId, perm)

  function status(b: MBinding): Pick<Binding, 'appliesTo' | 'unknown' | 'inert'> {
    const srv = deps.servers()
    const appliesTo = srv.filter((s) => covers(b.scope, s)).length
    const unknown =
      b.scope.kind === 'servers'
        ? (b.scope.servers ?? []).filter((id) => !srv.some((s) => s.id === id))
        : b.scope.kind === 'tags'
          ? (b.scope.tags ?? []).filter((t) => !srv.some((s) => s.tags.includes(t)))
          : []
    return { appliesTo, unknown, inert: b.scope.kind !== 'all' && appliesTo === 0 }
  }
  const bindingBody = (b: MBinding): Binding => ({
    id: b.id,
    roleId: b.roleId,
    roleName: roleName(b.roleId),
    scope: b.scope,
    ...status(b),
    managed: st.managed.bindings.includes(b.id),
  })
  /** a reader without rbac.manage gets role and scope kind only (no server ids, tags or counts), like the server */
  const bindingFor = (b: MBinding, full: boolean): Binding =>
    full
      ? bindingBody(b)
      : {
          id: b.id,
          roleId: b.roleId,
          roleName: roleName(b.roleId),
          scope: { kind: b.scope.kind },
          appliesTo: 0,
          unknown: [],
          inert: false,
        }
  const userBody = (u: MUser, full = true): AdminUser => {
    const p = pending(u)
    return {
      id: u.id,
      username: u.username,
      displayName: u.displayName,
      status: statusOf(u),
      provider: u.provider ?? 'local',
      createdAt: u.createdAt,
      lastLoginAt: u.lastLoginAt,
      groups: full && isProv(u) ? [...(u.groups ?? [])] : [],
      bindings: st.bindings.filter((b) => b.userId === u.id).map((b) => bindingFor(b, full)),
      pendingInvite: p ? { expiresAt: p.expiresAt, createdBy: p.createdBy } : null,
      twoFactor: sec.has(u.id),
      twoFactorRequired: requiresTwoFactor(u.id),
      twoFactorLockedUntil: sec.lockedUntil(u.id),
    }
  }

  /** what the security module knows of an account (set by it): does it hold a second factor, and the reset */
  const sec: { has: (id: string) => boolean; reset: (id: string) => void; lockedUntil: (id: string) => string | null } =
    { has: () => false, reset: () => {}, lockedUntil: () => null }
  /** a local account that holds a role requiring two-factor login, except the break-glass admin (provider accounts are exempt) */
  const requiresTwoFactor = (userId: string) => {
    const u = userById(userId)
    return !!u && !isProv(u) && u.id !== 'u_admin' && bindingsOfUser(u).some((b) => st.req2fa.includes(b.roleId))
  }
  /** the users whose access changed: the caller logs the current one out, like the backend ends sessions */
  let changed: (ids: string[]) => void = () => {}
  let lastTest: unknown = null
  const log = (actor: MUser | null, action: string, target = '', detail = '', serverId = '') => {
    st.audit.push({
      id: st.nextAudit++,
      ts: iso(),
      actorId: actor?.id ?? '',
      actor: actor?.username ?? '',
      serverId,
      action,
      target,
      detail,
    })
  }

  // ---- checks shared by the routes ----
  const lastSuperAdmin = (without: string | null, bindingId: number | null = null) => {
    const n = (skipUser: string | null, skipBinding: number | null) =>
      new Set(
        st.bindings
          .filter(
            (b) =>
              b.roleId === 'super_admin' &&
              b.scope.kind === 'all' &&
              b.id !== skipBinding &&
              b.userId !== skipUser &&
              !userById(b.userId)?.disabled,
          )
          .map((b) => b.userId),
      ).size
    return n(null, null) > 0 && n(without, bindingId) === 0
  }
  /** nobody grants what they do not hold (docs/api.md "Grant ceiling") */
  const mayGrant = (actor: MUser, perms: string[], sc: Scope) => {
    const srv = deps.servers()
    return perms.every((p) => {
      if (isGlobal(p)) return everywhere(actor.id, p)
      if (everywhere(actor.id, p)) return true
      if (sc.kind === 'all') return false
      const covered = srv.filter((s) => covers(sc, s))
      const unknown =
        sc.kind === 'servers'
          ? (sc.servers ?? []).some((id) => !srv.some((s) => s.id === id))
          : (sc.tags ?? []).some((t) => !srv.some((s) => s.tags.includes(t)))
      return !unknown && covered.every((s) => can(actor.id, p, s))
    })
  }
  const mayManage = (actor: MUser, userId: string) =>
    bindingsOfUser(userById(userId) ?? ({ id: userId } as MUser)).every((b) =>
      mayGrant(actor, role(b.roleId)?.permissions ?? [], b.scope),
    )
  const cleanScope = (sc: Scope): Scope => {
    const uniq = (l?: string[]) => [...new Set((l ?? []).map((x) => x.trim()).filter(Boolean))]
    const srv = deps.servers()
    if (sc?.kind === 'all') return { kind: 'all' }
    if (sc?.kind === 'servers') {
      const l = uniq(sc.servers)
      if (!l.length || l.length > 100) throw new ApiError(400, 'bad_request')
      if (l.some((id) => !srv.some((s) => s.id === id))) throw new ApiError(400, 'invalid_server', { field: 'scope' })
      return { kind: 'servers', servers: l }
    }
    if (sc?.kind === 'tags') {
      const l = uniq(sc.tags)
      if (!l.length || l.length > 100) throw new ApiError(400, 'bad_request')
      return { kind: 'tags', tags: l }
    }
    throw new ApiError(400, 'bad_request')
  }
  const checkBinding = (actor: MUser, roleId: string, scope: Scope): Scope => {
    const r = role(roleId)
    const sc = cleanScope(scope)
    if (!r || (roleId === 'super_admin' && sc.kind !== 'all')) throw new ApiError(400, 'bad_request')
    if (!mayGrant(actor, r.permissions, sc)) throw new ApiError(403, 'forbidden', { reason: 'grant' })
    return sc
  }
  const roleBody = (r: MRole): Role => ({
    id: r.id,
    name: r.name,
    builtin: BUILTIN.has(r.id),
    editable: !BUILTIN.has(r.id),
    permissions: inOrder(r.permissions),
    bindings: st.bindings
      .filter((b) => b.roleId === r.id)
      .map((b) => ({
        id: b.id,
        userId: b.userId,
        username: userById(b.userId)?.username ?? b.userId,
        scope: b.scope,
        managed: st.managed.bindings.includes(b.id),
      })),
    requireTwoFactor: st.req2fa.includes(r.id),
    managed: st.managed.roles.includes(r.id),
  })
  const normalPerms = (list: unknown): string[] => {
    const l = Array.isArray(list) ? (list as string[]) : []
    if (l.some((p) => !known(p))) throw new ApiError(400, 'bad_request', { field: 'permissions' })
    if (l.some((p) => requires(p) && !l.includes(requires(p))))
      throw new ApiError(400, 'bad_request', { field: 'permissions', reason: 'dependency' })
    return inOrder(l)
  }
  const nameTaken = (name: string, except = '') =>
    [...TEMPLATES, ...st.roles].some((r) => r.id !== except && r.name.toLowerCase() === name.toLowerCase())
  const validName = (n: unknown): string => {
    const s = String(n ?? '').trim()
    if (!s || s.length > 64) throw new ApiError(400, 'bad_request', { field: 'name' })
    return s
  }

  function explain(userId: string, perm: string, s: Srv | null): AccessCheck {
    const u = userById(userId)!
    const out: AccessCheck = { permission: perm, global: isGlobal(perm), allowed: false, via: [] }
    if (u.disabled) return { ...out, reason: 'disabled' }
    const gs = grantsOf(userId)
    const holding = gs.filter((g) => g.perms.includes(perm))
    const deciding = holding.filter((g) => (isGlobal(perm) ? g.scope.kind === 'all' : !!s && covers(g.scope, s)))
    if (deciding.length && requires(perm) && !can(userId, requires(perm), s))
      return { ...out, reason: 'needs_identifiers' }
    if (deciding.length)
      return {
        ...out,
        allowed: true,
        via: deciding.map((g) => ({
          bindingId: g.bindingId,
          roleId: g.roleId,
          roleName: roleName(g.roleId),
          scope: g.scope,
        })),
      }
    return { ...out, reason: holding.length ? (isGlobal(perm) ? 'global_needs_all' : 'outside_scope') : 'no_grant' }
  }

  // ---- login / setup / invites ----
  function login(username: string, password: string): MUser {
    const u = byName(username)
    const seeded = u && ['u_admin', 'u_mod', 'u_viewer'].includes(u.id) && u.password === null
    if (
      !u ||
      u.disabled ||
      isProv(u) ||
      (st.localOff && u.username !== 'admin') ||
      (u.password === null ? !seeded : u.password !== password) ||
      password === 'wrong'
    )
      throw new ApiError(401, 'invalid_credentials')
    u.lastLoginAt = iso()
    log(u, 'login', '127.0.0.1')
    save()
    return u
  }
  const inviteOf = (token: unknown) => {
    const i = st.invites.find((x) => x.token === token)
    const u = i && userById(i.userId)
    if (!i || !u || u.disabled || i.used || i.revoked || Date.parse(i.expiresAt) <= Date.now())
      throw new ApiError(404, 'invite_invalid')
    return { i, u }
  }
  const newInvite = (u: MUser, by: string) => {
    for (const i of st.invites) if (i.userId === u.id && !i.used) i.revoked = true
    const i: MInvite = {
      token: rid() + rid().slice(0, 11),
      userId: u.id,
      createdBy: by,
      createdAt: iso(),
      expiresAt: iso(Date.now() + INVITE_TTL_MS),
      used: false,
      revoked: false,
    }
    i.token = i.token.slice(0, 43)
    st.invites.push(i)
    return { token: i.token, expiresAt: i.expiresAt }
  }

  /** public routes (no session): the invite link and the first-run setup */
  function handlePublic(method: string, path: string, body: any): { user?: MUser; result?: unknown } | typeof NO_MATCH {
    if (path === '/auth/providers' && method === 'GET')
      return {
        result: {
          local: !st.localOff,
          providers: st.providers.filter((p) => p.enabled).map((p) => ({ id: p.id, kind: p.kind, name: p.name })),
        },
      }
    if (path === '/auth/mock-provider-login' && method === 'POST') {
      const p = st.providers.find((x) => x.id === body?.provider && x.enabled)
      if (!p) throw new ApiError(404, 'not_found')
      const mods = body?.identity === 'mods'
      const ext = mods ? '4242' : '1717'
      let u = st.users.find((x) => x.provider === p.id && x.ext === ext)
      if (!u) {
        u = {
          id: `u_${rid().slice(0, 10)}`,
          username: `${p.id}-${ext}`,
          displayName: mods ? 'Mia (mods)' : 'Nico (new)',
          password: null,
          disabled: false,
          createdAt: iso(),
          lastLoginAt: null,
          provider: p.id,
          ext,
        }
        st.users.push(u)
        log(u, 'user.create', u.username, `first login at ${p.id}`)
      }
      if (u.disabled) throw new ApiError(401, 'invalid_credentials')
      u.groups = mods ? [p.kind === 'discord' ? `discord:${p.guildId}:900000000000001` : `group:${p.id}:mods`] : []
      u.lastLoginAt = iso()
      log(u, 'provider.login', p.id)
      save()
      return { user: u }
    }
    if (path === '/invite/lookup' && method === 'POST') {
      const { u, i } = inviteOf(body?.token)
      return { result: { username: u.username, displayName: u.displayName, expiresAt: i.expiresAt } }
    }
    if (path === '/invite/accept' && method === 'POST') {
      const { i, u } = inviteOf(body?.token)
      if (checkNewPassword(String(body?.password ?? '')) !== 'ok')
        throw new ApiError(400, 'bad_request', { field: 'password' })
      i.used = true
      u.password = String(body.password)
      u.lastLoginAt = iso()
      for (const x of st.invites) if (x.userId === u.id && !x.used) x.revoked = true
      log(u, 'invite.accept', u.username)
      changed([u.id])
      save()
      return { user: u }
    }
    if (path === '/setup') {
      if (!st.setup || st.users.length) throw new ApiError(404, 'not_found')
      if (method === 'GET') return { result: { required: true } }
      if (method === 'POST') {
        const norm = (s: unknown) =>
          String(s ?? '')
            .toUpperCase()
            .replace(/[- ]/g, '')
        if (norm(body?.code) !== norm(MOCK_SETUP_CODE)) throw new ApiError(403, 'invalid_setup_code')
        const name = String(body?.username ?? '').trim()
        if (!/^[A-Za-z0-9._-]{3,32}$/.test(name)) throw new ApiError(400, 'bad_request', { field: 'username' })
        if (checkNewPassword(String(body?.password ?? '')) !== 'ok')
          throw new ApiError(400, 'bad_request', { field: 'password' })
        const u: MUser = {
          id: `u_${name.toLowerCase()}`,
          username: name,
          displayName: String(body?.displayName ?? '').trim() || name,
          password: String(body.password),
          disabled: false,
          createdAt: iso(),
          lastLoginAt: iso(),
        }
        st.users.push(u)
        st.bindings.push({ id: st.nextBinding++, userId: u.id, roleId: 'super_admin', scope: { kind: 'all' } })
        st.setup = false
        log(u, 'setup.complete', u.username)
        save()
        return { user: u }
      }
    }
    return NO_MATCH
  }

  /** routes of a logged-in user; throws ApiError, returns NO_MATCH for other paths */
  function handle(me: MUser, method: string, path: string, qp: URLSearchParams, body: any): unknown {
    const need = (perm: string) => {
      if (!everywhere(me.id, perm)) throw new ApiError(403, 'forbidden')
    }
    let m: RegExpMatchArray | null
    const userOr404 = (id: string) => {
      const u = userById(id)
      if (!u) throw new ApiError(404, 'not_found')
      return u
    }
    const manageable = (id: string) => {
      const u = userOr404(id)
      if (!mayManage(me, u.id)) throw new ApiError(403, 'forbidden', { reason: 'grant' })
      return u
    }
    const full = () => everywhere(me.id, 'rbac.manage')
    if (path === '/users' && method === 'GET') {
      need('users.manage')
      const f = full()
      return [...st.users].sort((a, b) => a.username.localeCompare(b.username)).map((u) => userBody(u, f))
    }
    if (path === '/users' && method === 'POST') {
      need('users.manage')
      const bindings = (body?.bindings ?? []) as { roleId: string; scope: Scope }[]
      if (bindings.length > 20) throw new ApiError(400, 'bad_request', { field: 'bindings' })
      if (bindings.length) need('rbac.manage')
      const name = String(body?.username ?? '').trim()
      if (!/^[A-Za-z0-9._-]{3,32}$/.test(name)) throw new ApiError(400, 'bad_request', { field: 'username' })
      const scopes = bindings.map((b) => checkBinding(me, b.roleId, b.scope))
      if (byName(name)) throw new ApiError(409, 'user_taken')
      const u: MUser = {
        id: `u_${rid().slice(0, 12)}`,
        username: name,
        displayName: String(body?.displayName ?? '').trim() || name,
        password: null,
        disabled: false,
        createdAt: iso(),
        lastLoginAt: null,
      }
      st.users.push(u)
      bindings.forEach((b, i) => {
        st.bindings.push({ id: st.nextBinding++, userId: u.id, roleId: b.roleId, scope: scopes[i]! })
        log(me, 'binding.add', u.username, `${b.roleId} ${scopes[i]!.kind}`)
      })
      const invite = newInvite(u, me.username)
      log(me, 'user.create', u.username)
      log(me, 'invite.create', u.username)
      save()
      return { user: userBody(u, full()), invite }
    }
    if ((m = path.match(/^\/users\/([^/]+)$/))) {
      need('users.manage')
      const u = userOr404(m[1]!)
      if (method === 'GET') return userBody(u, full())
      manageable(u.id)
      if (method === 'PATCH') {
        if (typeof body?.displayName === 'string') {
          if (body.displayName.length > 64) throw new ApiError(400, 'bad_request', { field: 'displayName' })
          u.displayName = body.displayName.trim() || u.username
          log(me, 'user.update', u.username, 'displayName')
        }
        if (typeof body?.disabled === 'boolean' && body.disabled !== u.disabled) {
          if (body.disabled && lastSuperAdmin(u.id)) throw new ApiError(409, 'lockout')
          u.disabled = body.disabled
          log(me, body.disabled ? 'user.disable' : 'user.enable', u.username)
          if (body.disabled) changed([u.id])
        }
        save()
        return userBody(u, full())
      }
      if (method === 'DELETE') {
        if (lastSuperAdmin(u.id)) throw new ApiError(409, 'lockout')
        st.users = st.users.filter((x) => x !== u)
        st.bindings = st.bindings.filter((b) => b.userId !== u.id)
        st.invites = st.invites.filter((i) => i.userId !== u.id)
        log(me, 'user.delete', u.username)
        changed([u.id])
        save()
        return undefined
      }
    }
    if ((m = path.match(/^\/users\/([^/]+)\/invite$/))) {
      need('users.manage')
      const u = manageable(m[1]!)
      if (method === 'POST') {
        if (u.id === me.id) throw new ApiError(403, 'forbidden', { reason: 'self' }) // the password change is the way
        if (u.disabled) throw new ApiError(409, 'user_disabled')
        const inv = newInvite(u, me.username)
        log(me, 'invite.create', u.username)
        save()
        return inv
      }
      if (method === 'DELETE') {
        for (const i of st.invites) if (i.userId === u.id && !i.used) i.revoked = true
        log(me, 'invite.revoke', u.username)
        save()
        return undefined
      }
    }
    if ((m = path.match(/^\/users\/([^/]+)\/two-factor$/)) && method === 'DELETE') {
      need('users.manage')
      const u = manageable(m[1]!)
      if (u.id === me.id) throw new ApiError(403, 'forbidden', { reason: 'self' }) // the account page, with a fresh check, is the way
      sec.reset(u.id)
      log(me, 'twofactor.reset', u.username)
      changed([u.id])
      save()
      return undefined
    }
    if ((m = path.match(/^\/users\/([^/]+)\/bindings$/)) && method === 'POST') {
      need('rbac.manage')
      const u = userOr404(m[1]!)
      const sc = checkBinding(me, String(body?.roleId ?? ''), body?.scope)
      const b: MBinding = { id: st.nextBinding++, userId: u.id, roleId: body.roleId, scope: sc }
      st.bindings.push(b)
      log(me, 'binding.add', u.username, `${b.roleId} ${sc.kind}`)
      changed([u.id])
      save()
      return bindingBody(b)
    }
    if ((m = path.match(/^\/bindings\/(\d+)$/)) && method === 'DELETE') {
      need('rbac.manage')
      const b = st.bindings.find((x) => x.id === Number(m![1]))
      if (!b) throw new ApiError(404, 'not_found')
      if (st.managed.bindings.includes(b.id)) throw new ApiError(409, 'managed_by_config', { object: 'binding' })
      const before = everywhere(me.id, 'rbac.manage')
      if (b.subject) {
        if (!mayGrant(me, role(b.roleId)?.permissions ?? [], b.scope))
          throw new ApiError(403, 'forbidden', { reason: 'grant' })
        st.bindings = st.bindings.filter((x) => x !== b)
        log(me, 'binding.remove', b.subject, `${b.roleId} ${b.scope.kind}`)
        changed(st.users.filter((u) => u.groups?.includes(b.subject!)).map((u) => u.id))
        save()
        return undefined
      }
      if (lastSuperAdmin(null, b.id)) throw new ApiError(409, 'lockout')
      if (before && b.userId === me.id) {
        const keep = st.bindings.filter((x) => x.userId === me.id && x.id !== b.id)
        if (!keep.some((x) => x.scope.kind === 'all' && role(x.roleId)?.permissions.includes('rbac.manage')))
          throw new ApiError(409, 'lockout')
      }
      if (!mayGrant(me, role(b.roleId)?.permissions ?? [], b.scope))
        throw new ApiError(403, 'forbidden', { reason: 'grant' })
      st.bindings = st.bindings.filter((x) => x !== b)
      log(me, 'binding.remove', userById(b.userId)?.username ?? b.userId, `${b.roleId} ${b.scope.kind}`)
      changed([b.userId])
      save()
      return undefined
    }
    // ---- providers, group bindings, local login ----
    const pbody = (p: MProvider) => ({
      id: p.id,
      kind: p.kind,
      name: p.name,
      enabled: p.enabled,
      issuer: p.issuer,
      clientId: p.clientId,
      clientSecretSet: p.secretSet,
      scopes: p.scopes,
      groupClaim: p.groupClaim,
      allowedEmailDomains: p.domains,
      guildId: p.guildId,
      users: st.users.filter((u) => u.provider === p.id).length,
      issuerLocked: st.users.some((u) => u.provider === p.id),
      redirectUri: `${MOCK_PUBLIC_URL}/api/auth/callback/${p.id}`,
      managed: st.managed.providers.includes(p.id),
    })
    const needAuth = () => need('auth.manage')
    if (path === '/providers' && method === 'GET') {
      needAuth()
      return {
        publicUrl: MOCK_PUBLIC_URL,
        callbackBase: `${MOCK_PUBLIC_URL}/api/auth/callback/`,
        localLogin: !st.localOff,
        localLoginManaged: !!deps.localLoginManaged?.(),
        providers: st.providers.map(pbody),
      }
    }
    if (path === '/providers' && method === 'POST') {
      needAuth()
      const kind = body?.kind === 'discord' ? 'discord' : body?.kind === 'oidc' ? 'oidc' : ''
      const id = kind === 'discord' ? 'discord' : String(body?.id ?? '')
      if (
        !kind ||
        !/^[a-z][a-z0-9-]{1,23}$/.test(id) ||
        id === 'local' ||
        (kind === 'oidc' && id === 'discord') ||
        !body?.name ||
        !body?.clientId ||
        !body?.clientSecret ||
        (kind === 'oidc' && !/^https:\/\//.test(String(body?.issuer ?? ''))) ||
        (kind === 'discord' && !/^\d{5,25}$/.test(String(body?.guildId ?? '')))
      )
        throw new ApiError(400, 'bad_request')
      if (st.providers.some((p) => p.id === id)) throw new ApiError(409, 'provider_id_taken')
      if (st.providers.some((p) => p.name.toLowerCase() === String(body.name).toLowerCase()))
        throw new ApiError(409, 'provider_name_taken')
      const p: MProvider = {
        id,
        kind,
        name: String(body.name),
        enabled: false,
        issuer: body.issuer,
        clientId: String(body.clientId),
        secretSet: true,
        scopes: kind === 'oidc' ? (body.scopes?.length ? body.scopes : ['openid', 'profile', 'email']) : undefined,
        groupClaim: kind === 'oidc' ? body.groupClaim || 'groups' : undefined,
        domains: body.allowedEmailDomains ?? [],
        guildId: body.guildId,
      }
      st.providers.push(p)
      log(me, 'provider.create', id, kind)
      save()
      return pbody(p)
    }
    if (path === '/providers/test-result' && method === 'GET') {
      needAuth()
      const r = lastTest
      lastTest = null
      if (!r) throw new ApiError(404, 'not_found')
      return r
    }
    if ((m = path.match(/^\/providers\/([^/]+)(\/test)?$/))) {
      needAuth()
      const p = st.providers.find((x) => x.id === m![1])
      if (!p) throw new ApiError(404, 'not_found')
      if (!m[2] && method !== 'GET' && st.managed.providers.includes(p.id))
        throw new ApiError(409, 'managed_by_config', { object: 'provider' })
      if (m[2] && method === 'POST') {
        log(me, 'provider.test', p.id, 'started')
        const groups =
          p.kind === 'discord'
            ? [`discord:${p.guildId}:${p.guildId}`, `discord:${p.guildId}:900000000000001`]
            : [`group:${p.id}:mods`, `group:${p.id}:unbound`]
        const bs = st.bindings
          .filter((b) => b.subject && groups.includes(b.subject))
          .map((b) => ({ subject: b.subject!, roleId: b.roleId, roleName: roleName(b.roleId), scope: b.scope }))
        lastTest = {
          providerId: p.id,
          subject: p.kind === 'discord' ? '111111111111' : 'f3a9-demo',
          name: 'Admin (test)',
          email: p.kind === 'oidc' ? 'admin@example.org' : '',
          groups,
          bindings: bs,
          noAccess: !bs.length,
        }
        return { url: `/providers?test=${p.id}` }
      }
      if (method === 'PATCH') {
        if (typeof body?.enabled === 'boolean' && body.enabled !== p.enabled) {
          p.enabled = body.enabled
          if (!p.enabled) changed(st.users.filter((u) => u.provider === p.id).map((u) => u.id))
        }
        if (typeof body?.name === 'string' && body.name.trim()) p.name = body.name.trim()
        if (typeof body?.clientId === 'string' && body.clientId) p.clientId = body.clientId
        if (typeof body?.issuer === 'string' && body.issuer !== p.issuer) {
          if (!body?.clientSecret) throw new ApiError(400, 'bad_request', { field: 'clientSecret' })
          if (st.users.some((u) => u.provider === p.id)) throw new ApiError(409, 'issuer_locked')
          p.issuer = body.issuer
        }
        if (Array.isArray(body?.scopes)) p.scopes = body.scopes
        if (typeof body?.groupClaim === 'string') p.groupClaim = body.groupClaim
        if (Array.isArray(body?.allowedEmailDomains)) p.domains = body.allowedEmailDomains
        if (typeof body?.guildId === 'string' && body.guildId) p.guildId = body.guildId
        if (body?.clientSecret) p.secretSet = true
        log(me, 'provider.update', p.id, body?.clientSecret ? 'settings, client secret replaced' : 'settings')
        save()
        return pbody(p)
      }
      if (method === 'DELETE') {
        changed(st.users.filter((u) => u.provider === p.id).map((u) => u.id))
        st.providers = st.providers.filter((x) => x !== p)
        log(me, 'provider.delete', p.id)
        save()
        return undefined
      }
    }
    if (path === '/auth/local-login' && method === 'PUT') {
      needAuth()
      if (deps.localLoginManaged?.()) throw new ApiError(409, 'managed_by_config', { object: 'setting' })
      st.localOff = body?.enabled === false
      if (st.localOff) changed(st.users.filter((u) => !isProv(u) && u.username !== 'admin').map((u) => u.id))
      log(me, 'login.local_switch', '', st.localOff ? 'off' : 'on')
      save()
      return { localLogin: !st.localOff }
    }
    if (path === '/group-bindings' && method === 'GET') {
      need('rbac.manage')
      const known = new Map<string, number>()
      for (const u of st.users) for (const g of u.groups ?? []) known.set(g, (known.get(g) ?? 0) + 1)
      return {
        bindings: st.bindings.filter((b) => b.subject).map((b) => ({ ...bindingBody(b), subject: b.subject })),
        known: [...known].map(([subject, holders]) => ({
          subject,
          providerId: subject.startsWith('discord:') ? 'discord' : subject.split(':')[1],
          holders,
        })),
        providers: st.providers.map((p) => ({
          id: p.id,
          kind: p.kind,
          name: p.name,
          ...(p.kind === 'discord' ? { guildId: p.guildId } : {}),
        })),
      }
    }
    if (path === '/group-bindings' && method === 'POST') {
      need('rbac.manage')
      const subj = String(body?.subject ?? '')
      const ok = /^group:([a-z][a-z0-9-]{1,23}):\S(.*\S)?$/.exec(subj),
        dc = /^discord:(\d{5,25}):\d{5,25}$/.exec(subj)
      const prov = ok
        ? st.providers.find((p) => p.id === ok[1])
        : dc
          ? st.providers.find((p) => p.kind === 'discord' && p.guildId === dc[1])
          : undefined
      if (!prov || subj.length > 160 || body?.roleId === 'super_admin')
        throw new ApiError(400, 'bad_request', { field: 'subject' })
      const sc = checkBinding(me, String(body?.roleId ?? ''), body?.scope)
      const every = role('super_admin')?.permissions ?? []
      if (every.every((x) => role(String(body?.roleId))?.permissions.includes(x)))
        throw new ApiError(409, 'group_super_admin') // Super admin in all but name
      const b: MBinding = { id: st.nextBinding++, userId: '', subject: subj, roleId: body.roleId, scope: sc }
      st.bindings.push(b)
      log(me, 'binding.add', subj, `${b.roleId} ${sc.kind}`)
      changed(st.users.filter((u) => u.groups?.includes(subj)).map((u) => u.id))
      save()
      return { ...bindingBody(b), subject: subj }
    }
    if (path === '/roles' && method === 'GET') {
      need('rbac.manage')
      return {
        roles: [...TEMPLATES, ...[...st.roles].sort((a, b) => a.name.localeCompare(b.name))].map(roleBody),
        catalogue: CATALOGUE.filter((c) => c.permission !== 'settings.manage'),
      }
    }
    if (path === '/roles' && method === 'POST') {
      need('rbac.manage')
      const name = validName(body?.name),
        perms = normalPerms(body?.permissions)
      if (nameTaken(name)) throw new ApiError(409, 'role_name_taken')
      if (!perms.every((p) => everywhere(me.id, p))) throw new ApiError(403, 'forbidden', { reason: 'grant' })
      const r: MRole = { id: `r_${rid().slice(0, 10)}`, name, permissions: perms }
      st.roles.push(r)
      log(me, 'role.create', name, r.id)
      if (body?.requireTwoFactor === true) {
        st.req2fa.push(r.id)
        log(me, 'role.require_two_factor', name, 'on')
      }
      save()
      return roleBody(r)
    }
    if ((m = path.match(/^\/roles\/([^/]+)$/))) {
      need('rbac.manage')
      if (method !== 'GET' && st.managed.roles.includes(m![1]!))
        throw new ApiError(409, 'managed_by_config', { object: 'role' })
      const r = st.roles.find((x) => x.id === m![1])
      const flagOnly =
        method === 'PATCH' &&
        body?.name === undefined &&
        body?.permissions === undefined &&
        typeof body?.requireTwoFactor === 'boolean'
      if (BUILTIN.has(m[1]!) && !flagOnly) throw new ApiError(400, 'role_builtin')
      if (!r && !(BUILTIN.has(m[1]!) && flagOnly)) throw new ApiError(404, 'not_found')
      const setFlag = (rr: { id: string; name: string }) => {
        if (typeof body?.requireTwoFactor !== 'boolean' || body.requireTwoFactor === st.req2fa.includes(rr.id)) return
        if (!body.requireTwoFactor) {
          // turning it off lowers the security of every holder: the grant ceiling applies
          for (const b of st.bindings.filter((x) => x.roleId === rr.id))
            if (!mayGrant(me, role(rr.id)?.permissions ?? [], b.scope))
              throw new ApiError(403, 'forbidden', { reason: 'grant' })
        }
        st.req2fa = body.requireTwoFactor ? [...st.req2fa, rr.id] : st.req2fa.filter((x) => x !== rr.id)
        log(me, 'role.require_two_factor', rr.name, body.requireTwoFactor ? 'on' : 'off')
        changed(st.bindings.filter((b) => b.roleId === rr.id).map((b) => b.userId))
      }
      if (flagOnly && BUILTIN.has(m[1]!)) {
        const tpl = role(m[1]!)!
        setFlag(tpl)
        save()
        return roleBody(tpl)
      }
      if (!r) throw new ApiError(404, 'not_found')
      if (method === 'PATCH') {
        const name = body?.name !== undefined ? validName(body.name) : r.name
        if (nameTaken(name, r.id)) throw new ApiError(409, 'role_name_taken')
        let perms = r.permissions
        if (body?.permissions !== undefined) {
          perms = normalPerms(body.permissions)
          // what the editor could not grant it may not take away either
          const changedPerms = [
            ...perms.filter((p) => !r.permissions.includes(p)),
            ...r.permissions.filter((p) => !perms.includes(p)),
          ]
          if (!changedPerms.every((p) => everywhere(me.id, p)))
            throw new ApiError(403, 'forbidden', { reason: 'grant' })
          if (
            everywhere(me.id, 'rbac.manage') &&
            !perms.includes('rbac.manage') &&
            st.bindings.some((b) => b.roleId === r.id && b.userId === me.id && b.scope.kind === 'all')
          ) {
            const other = st.bindings.some(
              (b) =>
                b.userId === me.id &&
                b.scope.kind === 'all' &&
                b.roleId !== r.id &&
                role(b.roleId)?.permissions.includes('rbac.manage'),
            )
            if (!other) throw new ApiError(409, 'lockout')
          }
        }
        r.name = name
        r.permissions = perms
        setFlag(r)
        log(me, 'role.update', name, r.id)
        changed(st.bindings.filter((b) => b.roleId === r.id).map((b) => b.userId))
        save()
        return roleBody(r)
      }
      if (method === 'DELETE') {
        const used = st.bindings.filter((b) => b.roleId === r.id)
        if (used.length) throw new ApiError(409, 'role_in_use', { count: String(used.length) })
        st.roles = st.roles.filter((x) => x !== r)
        log(me, 'role.delete', r.name, r.id)
        save()
        return undefined
      }
    }
    if (path === '/access/check' && method === 'GET') {
      need('rbac.manage')
      const u = userById(qp.get('user') ?? '')
      if (!u) throw new ApiError(404, 'not_found')
      const sid = qp.get('server') ?? ''
      const s = sid ? (deps.servers().find((x) => x.id === sid) ?? null) : null
      if (sid && !s) throw new ApiError(404, 'not_found')
      const one = qp.get('permission')
      if (one && !known(one)) throw new ApiError(400, 'bad_request', { field: 'permission' })
      const perms = one ? [one] : CATALOGUE.map((e) => e.permission)
      if (!s && perms.some((p) => !isGlobal(p))) throw new ApiError(400, 'bad_request', { field: 'server' })
      return { user: u.username, server: sid, checks: perms.map((p) => explain(u.id, p, s)) }
    }
    if (path === '/access/targets' && method === 'GET') {
      need('rbac.manage')
      const srv = deps.servers(),
        counts = new Map<string, number>()
      for (const s of srv) for (const t of s.tags) counts.set(t, (counts.get(t) ?? 0) + 1)
      return {
        servers: srv,
        tags: [...counts].map(([tag, servers]) => ({ tag, servers })).sort((a, b) => a.tag.localeCompare(b.tag)),
        users: st.users.map((u) => ({
          id: u.id,
          username: u.username,
          displayName: u.displayName,
          status: statusOf(u),
        })),
      }
    }
    if (path === '/audit' && method === 'GET') {
      if (!anywhere(me.id, 'audit.view')) throw new ApiError(403, 'forbidden')
      const srv = deps.servers()
      const all = everywhere(me.id, 'audit.view')
      const allowed = new Set(
        srv.filter((s) => can(me.id, 'audit.view', s) && can(me.id, 'servers.view', s)).map((s) => s.id),
      )
      const from = qp.get('from') ? Date.parse(qp.get('from')!) : NaN,
        to = qp.get('to') ? Date.parse(qp.get('to')!) : NaN
      if ((qp.get('from') && Number.isNaN(from)) || (qp.get('to') && Number.isNaN(to)))
        throw new ApiError(400, 'bad_request', { field: 'from' })
      const rows = [...st.audit]
        .reverse()
        .filter(
          (e) =>
            (all || (e.serverId !== '' && allowed.has(e.serverId))) &&
            (!qp.get('actor') || e.actor.toLowerCase() === qp.get('actor')!.toLowerCase()) &&
            (!qp.get('server') || e.serverId === qp.get('server')) &&
            (!qp.get('action') || e.action === qp.get('action')) &&
            (Number.isNaN(from) || Date.parse(e.ts) >= from) &&
            (Number.isNaN(to) || Date.parse(e.ts) <= to),
        )
      const limit = Math.min(200, Math.max(1, Number(qp.get('limit')) || 50)),
        offset = Math.max(0, Number(qp.get('offset')) || 0)
      const page = rows.slice(offset, offset + limit).map((e) => {
        const s = srv.find((x) => x.id === e.serverId)
        const sees = s ? can(me.id, 'players.view_identifiers', s) : everywhere(me.id, 'players.view_identifiers')
        return sees ? e : { ...e, target: deps.redact(e.target), detail: deps.redact(e.detail) }
      })
      return new PagedResult(page, rows.length)
    }
    return NO_MATCH
  }

  return {
    managedCounts: () => ({
      roles: st.managed.roles.length,
      bindings: st.managed.bindings.length,
      providers: st.managed.providers.length,
    }),
    /** what the UI owns (for the export): custom roles, bindings of users, providers */
    snapshot: () => ({
      roles: st.roles
        .filter((r) => !st.managed.roles.includes(r.id))
        .map((r) => ({
          name: r.name,
          permissions: inOrder(r.permissions),
          requireTwoFactor: st.req2fa.includes(r.id),
        })),
      bindings: st.bindings
        .filter((b) => !st.managed.bindings.includes(b.id))
        .map((b) => ({
          user: userById(b.userId)?.username ?? '',
          group: b.subject ?? '',
          role: roleName(b.roleId),
          scope: b.scope,
        })),
      providers: st.providers
        .filter((p) => !st.managed.providers.includes(p.id))
        .map((p) => ({
          id: p.id,
          kind: p.kind,
          name: p.name,
          enabled: p.enabled,
          issuer: p.issuer ?? '',
          clientId: p.clientId,
          scopes: p.scopes ?? [],
          groupClaim: p.groupClaim ?? '',
          guildId: p.guildId ?? '',
        })),
    }),
    userExists: (name: string) => !!byName(name),
    handle,
    handlePublic,
    login,
    requiresTwoFactor,
    customRoleIds: () => st.roles.map((r) => r.id),
    role,
    roleName,
    checkBinding,
    log,
    save,
    covers: (sc: Scope, s: Srv) => covers(sc, s),
    bindingBody,
    setSecurity: (h: typeof sec) => {
      sec.has = h.has
      sec.reset = h.reset
      sec.lockedUntil = h.lockedUntil
    },
    isBreakGlass: (id: string) => id === 'u_admin',
    isProvider: (id: string) => {
      const u = userById(id)
      return !!u && isProv(u)
    },
    userById,
    status: (id: string) => {
      const u = userById(id)
      return u ? statusOf(u) : 'disabled'
    },
    byName,
    grantsOf,
    can,
    everywhere,
    anywhere,
    onAccessChanged(fn: (ids: string[]) => void) {
      changed = fn
    },
    /** the role name shown for the demo `?as=` accounts */
    reset() {
      st = fresh()
      save()
    },
    get setupPending() {
      return st.setup && st.users.length === 0
    },
  }
}
export type MockRbac = ReturnType<typeof createRbac>
