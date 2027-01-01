// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Mock mode of the second factor, passkeys, sessions and API tokens (docs/api.md). There is no authenticator: the
// demo code of an authenticator app is always 123456, a passkey prompt is a dialog (see lib/webauthn.ts). The state is
// kept in localStorage, like the rest of the mock accounts.
import { ApiError } from '../api/transport'
import type { Binding, Scope, Security, SessionRow, TokenInfo, TokenOptions } from '../api/types'
import type { MockRbac } from './rbac'
import { NO_MATCH } from './rbac'

export const MOCK_TOTP_CODE = '123456'
const MOCK_TOTP_SECRET = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
const KEY = 'panel.mock.security'
const iso = (t = Date.now()) => new Date(t).toISOString()
const rid = (n: number) =>
  Array.from(crypto.getRandomValues(new Uint8Array(n)), (b) => 'abcdefghjkmnpqrstuvwxyz23456789'[b % 31]).join('')
const recoveryCodes = () => Array.from({ length: 10 }, () => `${rid(4)}-${rid(4)}-${rid(4)}`)

interface SecUser {
  totp: boolean
  pending: boolean
  passkeys: { id: number; name: string; createdAt: string; lastUsedAt: string | null }[]
  passkeyLogin: boolean
  recovery: string[]
}
interface MToken {
  id: string
  name: string
  ownerId: string
  createdBy: string
  createdAt: string
  expiresAt: string
  lastUsedAt: string | null
  revokedAt: string | null
  bindings: { id: number; roleId: string; scope: Scope }[]
}
interface State {
  users: Record<string, SecUser>
  tokens: MToken[]
  nextPk: number
  nextBinding: number
}
interface Session {
  id: string
  method: string
  stage: string
  createdAt: string
  expiresAt: string
  current: boolean
}

export interface SecurityCtx {
  meId: string
  stage: 'full' | 'enrol'
  /** the session passed a strong check in the last five minutes (its login or a reauth) */
  fresh: boolean
  /** the session passed an explicit reauth in the last five minutes (the login does not count) */
  reauthed: boolean
  markFresh: () => void
  setStage: (s: 'full' | 'enrol') => void
  startSession: (id: string) => void
  endSession: () => void
}

/** the real cap is 20 wrong answers a day (auth.SecondFactorCap); the demo locks after 3 so it can be tried */
export const MOCK_LOCK_CAP = 3

export function createSecurity(rbac: MockRbac, servers: () => { id: string; name: string; tags: string[] }[]) {
  let st: State = (() => {
    try {
      const raw = localStorage.getItem(KEY)
      if (raw) return JSON.parse(raw) as State
    } catch {
      /* none */
    }
    return { users: {}, tokens: [], nextPk: 1, nextBinding: 9000 }
  })()
  const save = () => {
    try {
      localStorage.setItem(KEY, JSON.stringify(st))
    } catch {
      /* private mode */
    }
  }
  const of = (id: string): SecUser =>
    (st.users[id] ??= { totp: false, pending: false, passkeys: [], passkeyLogin: false, recovery: [] })
  const has = (id: string) => !!st.users[id] && (st.users[id].totp || st.users[id].passkeys.length > 0)

  /** sessions of the signed-in account (this tab's session and, once, one on another device) */
  let sessions: Session[] = []
  let pendingUser = ''
  let tries = 0
  /** wrong authenticator or recovery answers per account, and when the lock ends */
  const wrongAnswers: Record<string, number> = {}
  const lockedUntil = (id: string) => ((wrongAnswers[id] ?? 0) >= MOCK_LOCK_CAP ? iso(Date.now() + 86400000) : null)
  const lockedError = () => new ApiError(429, 'second_factor_locked', { retryAfter: '86400' })
  const countWrong = (id: string) => {
    wrongAnswers[id] = (wrongAnswers[id] ?? 0) + 1
  }
  rbac.setSecurity({
    has,
    reset: (id) => {
      delete st.users[id]
      delete wrongAnswers[id]
      save()
    },
    lockedUntil,
  })
  let passkeyCeremony = false

  // ---- the login ----
  function afterPassword(u: {
    id: string
  }): { twoFactor: { methods: string[]; expiresIn: number } } | { stage: 'full' | 'enrol' } {
    if (has(u.id)) {
      pendingUser = u.id
      tries = 0
      const s = of(u.id)
      return {
        twoFactor: {
          methods: [...(s.totp ? ['totp'] : []), ...(s.passkeys.length ? ['passkey'] : []), 'recovery'],
          expiresIn: 300,
        },
      }
    }
    return { stage: rbac.requiresTwoFactor(u.id) ? 'enrol' : 'full' }
  }
  function newSessions(method: string, stage: string) {
    sessions = [
      { id: rid(10), method, stage, createdAt: iso(), expiresAt: iso(Date.now() + 7 * 86400000), current: true },
      {
        id: rid(10),
        method: 'password',
        stage: 'full',
        createdAt: iso(Date.now() - 2 * 86400000),
        expiresAt: iso(Date.now() + 5 * 86400000),
        current: false,
      },
    ]
  }
  const ticket = () => {
    if (!pendingUser) throw new ApiError(401, 'two_factor_expired')
    return pendingUser
  }
  const wrong = () => {
    if (++tries >= 5) pendingUser = ''
    throw new ApiError(401, 'invalid_code')
  }

  /** public routes: the second step and the passkey sign-in. user = the account that is now logged in. */
  function handlePublic(
    method: string,
    path: string,
    body: any,
  ): { user?: string; method?: string; result?: unknown } | typeof NO_MATCH {
    if (method !== 'POST') return NO_MATCH
    if (path === '/auth/2fa') {
      const uid = ticket(),
        s = of(uid)
      if (body?.method === 'totp' && lockedUntil(uid)) throw lockedError()
      if (body?.method === 'totp' && s.totp && String(body.code) !== MOCK_TOTP_CODE) countWrong(uid)
      if (body?.method === 'totp' && s.totp && String(body.code) === MOCK_TOTP_CODE) {
        pendingUser = ''
        newSessions('password+totp', 'full')
        rbac.log(rbac.userById(uid) ?? null, 'login', '127.0.0.1', 'password+totp')
        return { user: uid, method: 'password+totp' }
      }
      if (body?.method === 'recovery') {
        const code = String(body.code)
          .toLowerCase()
          .replace(/[^a-z0-9]/g, '')
        const i = s.recovery.findIndex((c) => c.replace(/-/g, '') === code)
        if (i < 0) {
          countWrong(uid)
          wrong()
        }
        s.recovery.splice(i, 1)
        pendingUser = ''
        save()
        newSessions('password+recovery', 'full')
        rbac.log(
          rbac.userById(uid) ?? null,
          'twofactor.recovery_used',
          rbac.userById(uid)?.username ?? '',
          `${s.recovery.length} left`,
        )
        return { user: uid, method: 'password+recovery', result: { recoveryLeft: s.recovery.length } }
      }
      return wrong() as never
    }
    if (path === '/auth/2fa/passkey/begin') {
      const uid = ticket()
      if (!of(uid).passkeys.length) throw new ApiError(409, 'no_passkey')
      return { result: { publicKey: { simulated: true } } }
    }
    if (path === '/auth/2fa/passkey/finish') {
      const uid = ticket()
      if (!body?.simulated) wrong()
      pendingUser = ''
      newSessions('password+passkey', 'full')
      const k = of(uid).passkeys[0]
      if (k) k.lastUsedAt = iso()
      save()
      return { user: uid, method: 'password+passkey' }
    }
    if (path === '/auth/passkey/begin') return { result: { publicKey: { simulated: true } } }
    if (path === '/auth/passkey/finish') {
      // the simulated authenticator belongs to the first account that allows passkey sign-in
      const uid = Object.keys(st.users).find(
        (id) =>
          st.users[id]!.passkeyLogin &&
          st.users[id]!.passkeys.length &&
          rbac.userById(id) &&
          rbac.status(id) !== 'disabled',
      )
      if (!body?.simulated || !uid) throw new ApiError(401, 'invalid_credentials')
      newSessions('passkey', 'full')
      return { user: uid, method: 'passkey' }
    }
    return NO_MATCH
  }

  // ---- the account ----
  const securityBody = (ctx: SecurityCtx): Security => {
    const s = of(ctx.meId)
    return {
      provider: rbac.userById(ctx.meId)?.provider ?? 'local',
      required: rbac.requiresTwoFactor(ctx.meId),
      breakGlass: rbac.isBreakGlass(ctx.meId),
      stage: ctx.stage,
      totp: s.totp,
      passkeys: s.passkeys.map((k) => ({ ...k })),
      passkeysAvailable: true,
      passkeyLogin: s.passkeyLogin,
      recoveryLeft: s.recovery.length,
      fresh: ctx.fresh,
      hasSecondFactor: has(ctx.meId),
      twoFactorLockedUntil: lockedUntil(ctx.meId),
    }
  }
  const reauthMethod = (ctx: SecurityCtx): Record<string, string> =>
    rbac.isProvider(ctx.meId)
      ? { method: 'provider', provider: rbac.userById(ctx.meId)?.provider ?? '' }
      : { method: has(ctx.meId) ? 'second' : 'password' }
  /** every sensitive action: the login or a reauth within five minutes, from every kind of account */
  const mustBeFresh = (ctx: SecurityCtx) => {
    if (!ctx.fresh) throw new ApiError(428, 'reauth_required', reauthMethod(ctx))
  }
  /** changes of the account's own factors: an explicit reauth (the enrolment-only session was just authenticated by its password) */
  const mustBeReauthed = (ctx: SecurityCtx) => {
    if (ctx.stage === 'enrol' ? !ctx.fresh : !ctx.reauthed)
      throw new ApiError(428, 'reauth_required', reauthMethod(ctx))
  }
  const afterFirst = (ctx: SecurityCtx, hadBefore: boolean, what: string) => {
    rbac.log(rbac.userById(ctx.meId) ?? null, 'twofactor.enable', rbac.userById(ctx.meId)?.username ?? '', what)
    const s = of(ctx.meId)
    let codes: string[] | null = null
    if (!hadBefore) {
      s.recovery = recoveryCodes()
      codes = [...s.recovery]
      sessions = sessions.filter((x) => x.current)
    }
    if (ctx.stage === 'enrol') {
      ctx.setStage('full')
      ctx.markFresh()
    } // the factor was just proven
    save()
    return codes
  }
  /** a QR code lookalike drawn from the demo secret (a real one is a PNG made on the server) */
  const fakeQr = () => {
    const n = 25,
      cells: string[] = []
    let h = 7
    for (const ch of MOCK_TOTP_SECRET) h = (h * 31 + ch.charCodeAt(0)) >>> 0
    const corner = (v: number) => (v < 7 ? v : v >= n - 7 ? v - (n - 7) : -1)
    for (let y = 0; y < n; y++)
      for (let x = 0; x < n; x++) {
        h = (h * 1103515245 + 12345) >>> 0
        const lx = corner(x),
          ly = corner(y)
        const finder =
          lx >= 0 &&
          ly >= 0 &&
          !(lx >= 0 && ly >= 0 && x >= 7 && y >= 7) &&
          (x < 7 || x >= n - 7) &&
          (y < 7 || y >= n - 7) &&
          !(x >= n - 7 && y >= n - 7)
        const on = finder
          ? lx === 0 || ly === 0 || lx === 6 || ly === 6 || (lx >= 2 && lx <= 4 && ly >= 2 && ly <= 4)
          : (h >> 16) & 1
        if (on) cells.push(`<rect x="${x + 2}" y="${y + 2}" width="1" height="1"/>`)
      }
    return `data:image/svg+xml,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n + 4} ${n + 4}" shape-rendering="crispEdges"><rect width="100%" height="100%" fill="#fff"/><g fill="#000">${cells.join('')}</g></svg>`)}`
  }

  const tokenBody = (t: MToken): TokenInfo => {
    const owner = t.ownerId ? (rbac.userById(t.ownerId)?.username ?? t.ownerId) : ''
    const status = t.revokedAt ? 'revoked' : Date.parse(t.expiresAt) <= Date.now() ? 'expired' : 'live'
    return {
      id: t.id,
      name: t.name,
      service: !t.ownerId,
      ownerId: t.ownerId,
      owner,
      createdBy: t.createdBy,
      createdAt: t.createdAt,
      expiresAt: t.expiresAt,
      lastUsedAt: t.lastUsedAt,
      revokedAt: t.revokedAt,
      status,
      bindings: t.bindings.map((b): Binding => ({
        id: b.id,
        roleId: b.roleId,
        roleName: rbac.roleName(b.roleId),
        scope: b.scope,
        appliesTo: servers().filter((s) => rbac.covers(b.scope, { id: s.id, name: s.name, tags: s.tags })).length,
        unknown: [],
        inert: false,
      })),
    }
  }
  const FORBIDDEN = new Set(['users.manage', 'rbac.manage', 'auth.manage'])
  const tokenForbidden = (roleId: string) =>
    roleId === 'super_admin' || (rbac.role(roleId)?.permissions ?? []).some((p) => FORBIDDEN.has(p))

  function handle(ctx: SecurityCtx, method: string, path: string, body: any): unknown {
    const me = rbac.userById(ctx.meId)!
    const local = () => {
      if (rbac.isProvider(ctx.meId)) throw new ApiError(409, 'provider_user')
    }
    let m: RegExpMatchArray | null
    if (path === '/account/security' && method === 'GET') {
      local()
      return securityBody(ctx)
    }
    if (path === '/account/reauth' && method === 'POST') {
      local()
      const s = of(ctx.meId)
      const v = String(body?.value ?? '')
      if (body?.method === 'password' && !has(ctx.meId)) {
        if (v === 'wrong' || !v) throw new ApiError(401, 'invalid_code')
      } else if (body?.method === 'totp' && s.totp) {
        if (lockedUntil(ctx.meId)) throw lockedError()
        if (v !== MOCK_TOTP_CODE) {
          countWrong(ctx.meId)
          throw new ApiError(401, 'invalid_code')
        }
      } else if (body?.method === 'recovery' && has(ctx.meId)) {
        const i = s.recovery.findIndex((c) => c.replace(/-/g, '') === v.toLowerCase().replace(/[^a-z0-9]/g, ''))
        if (i < 0) {
          countWrong(ctx.meId)
          throw new ApiError(401, 'invalid_code')
        }
        s.recovery.splice(i, 1)
        save()
      } else throw new ApiError(409, 'reauth_method')
      ctx.markFresh()
      return undefined
    }
    // mock mode only: the provider login again (the real one leaves the page and comes back with ?reauth=ok)
    if (path === '/auth/mock-provider-reauth' && method === 'POST') {
      if (!rbac.isProvider(ctx.meId)) throw new ApiError(409, 'reauth_method')
      ctx.markFresh()
      return undefined
    }
    if (path === '/account/reauth/passkey/begin' && method === 'POST') {
      local()
      if (!of(ctx.meId).passkeys.length) throw new ApiError(409, 'no_passkey')
      return { publicKey: { simulated: true } }
    }
    if (path === '/account/reauth/passkey/finish' && method === 'POST') {
      local()
      if (!body?.simulated) throw new ApiError(401, 'invalid_code')
      ctx.markFresh()
      return undefined
    }
    if (path === '/account/totp' && method === 'POST') {
      local()
      mustBeReauthed(ctx)
      if (of(ctx.meId).totp) throw new ApiError(409, 'totp_active')
      of(ctx.meId).pending = true
      save()
      return {
        secret: MOCK_TOTP_SECRET,
        uri: `otpauth://totp/RCON%20Commander:${me.username}?secret=${MOCK_TOTP_SECRET}&issuer=RCON+Commander&algorithm=SHA1&digits=6&period=30`,
        qr: fakeQr(),
      }
    }
    if (path === '/account/totp/confirm' && method === 'POST') {
      local()
      const s = of(ctx.meId)
      if (!s.pending || String(body?.code) !== MOCK_TOTP_CODE) throw new ApiError(401, 'invalid_code')
      const had = has(ctx.meId)
      s.totp = true
      s.pending = false
      return { recoveryCodes: afterFirst(ctx, had, 'totp') }
    }
    if (path === '/account/totp' && method === 'DELETE') {
      local()
      mustBeReauthed(ctx)
      const s = of(ctx.meId)
      if (s.totp && !s.passkeys.length && rbac.requiresTwoFactor(ctx.meId))
        throw new ApiError(409, 'two_factor_required')
      s.totp = false
      if (!has(ctx.meId)) {
        s.recovery = []
        s.passkeyLogin = false
      }
      rbac.log(me, 'twofactor.disable', me.username, 'totp')
      save()
      return undefined
    }
    if (path === '/account/recovery-codes' && method === 'POST') {
      local()
      if (!has(ctx.meId)) throw new ApiError(409, 'no_second_factor')
      mustBeReauthed(ctx)
      const s = of(ctx.meId)
      s.recovery = recoveryCodes()
      save()
      rbac.log(me, 'twofactor.recovery_regenerate', me.username)
      return { recoveryCodes: [...s.recovery] }
    }
    if (path === '/account/passkeys/begin' && method === 'POST') {
      local()
      mustBeReauthed(ctx)
      if (of(ctx.meId).passkeys.length >= 10) throw new ApiError(409, 'too_many_passkeys')
      const name = String(body?.name ?? '').trim() || 'Passkey'
      if (name.length > 64) throw new ApiError(400, 'bad_request', { field: 'name' })
      passkeyCeremony = true
      ;(of(ctx.meId) as SecUser & { next?: string }).next = name
      return { publicKey: { simulated: true } }
    }
    if (path === '/account/passkeys/finish' && method === 'POST') {
      local()
      const s = of(ctx.meId) as SecUser & { next?: string }
      if (!passkeyCeremony || !body?.simulated) throw new ApiError(400, 'invalid_passkey')
      passkeyCeremony = false
      const had = has(ctx.meId)
      const k = { id: st.nextPk++, name: s.next ?? 'Passkey', createdAt: iso(), lastUsedAt: null }
      s.passkeys.push(k)
      delete s.next
      rbac.log(me, 'passkey.add', me.username, k.name)
      return { id: k.id, recoveryCodes: afterFirst(ctx, had, `passkey ${k.name}`) }
    }
    if ((m = path.match(/^\/account\/passkeys\/(\d+)$/))) {
      local()
      const s = of(ctx.meId)
      const k = s.passkeys.find((x) => x.id === Number(m![1]))
      if (!k) throw new ApiError(404, 'not_found')
      if (method === 'PATCH') {
        const n = String(body?.name ?? '').trim()
        if (!n || n.length > 64) throw new ApiError(400, 'bad_request', { field: 'name' })
        k.name = n
        save()
        return undefined
      }
      if (method === 'DELETE') {
        mustBeReauthed(ctx)
        if (!s.totp && s.passkeys.length === 1 && rbac.requiresTwoFactor(ctx.meId))
          throw new ApiError(409, 'two_factor_required')
        s.passkeys = s.passkeys.filter((x) => x !== k)
        if (!s.passkeys.length) s.passkeyLogin = false
        if (!has(ctx.meId)) s.recovery = []
        rbac.log(me, 'passkey.remove', me.username, String(k.id))
        save()
        return undefined
      }
    }
    if (path === '/account/passkey-login' && method === 'PUT') {
      local()
      mustBeReauthed(ctx)
      const s = of(ctx.meId)
      if (body?.enabled && !s.passkeys.length) throw new ApiError(409, 'no_passkey')
      s.passkeyLogin = !!body?.enabled
      rbac.log(me, 'passkey.login_switch', me.username, String(!!body?.enabled))
      save()
      return undefined
    }
    if (path === '/account/sessions' && method === 'GET') {
      local()
      if (!sessions.length) newSessions('password', ctx.stage)
      return sessions.map((s): SessionRow => ({ ...s }))
    }
    if ((m = path.match(/^\/account\/sessions\/([^/]+)$/)) && method === 'DELETE') {
      const s = sessions.find((x) => x.id === m![1])
      if (!s) throw new ApiError(404, 'not_found')
      if (!s.current) mustBeFresh(ctx)
      if (s.current) ctx.endSession()
      sessions = sessions.filter((x) => x !== s)
      return undefined
    }
    if (path === '/account/sessions' && method === 'DELETE') {
      mustBeFresh(ctx)
      sessions = sessions.filter((s) => s.current)
      rbac.log(me, 'session.revoke', me.username, 'all others')
      return undefined
    }

    // ---- API tokens ----
    const mayRevoke = (t: MToken) =>
      t.ownerId === ctx.meId ||
      rbac.everywhere(ctx.meId, 'auth.manage') ||
      (!t.ownerId && rbac.everywhere(ctx.meId, 'rbac.manage'))
    if (path === '/tokens' && method === 'GET') return st.tokens.filter(mayRevoke).map(tokenBody).reverse()
    if (path === '/tokens/options' && method === 'GET') {
      const vis = servers().filter((s) => rbac.can(ctx.meId, 'servers.view', s))
      const counts = new Map<string, number>()
      for (const s of vis) for (const t of s.tags) counts.set(t, (counts.get(t) ?? 0) + 1)
      const any = (p: string) => rbac.anywhere(ctx.meId, p)
      const roles = (['viewer', 'moderator', 'admin', ...(st.tokens.length ? [] : [])] as string[])
        .concat(rbac.customRoleIds())
        .map((id) => rbac.role(id))
        .filter((r): r is NonNullable<typeof r> => !!r && !tokenForbidden(r.id) && r.permissions.every(any))
      const opts: TokenOptions = {
        servers: vis,
        tags: [...counts].map(([tag, n]) => ({ tag, servers: n })).sort((a, b) => a.tag.localeCompare(b.tag)),
        users: [],
        roles: roles.map((r) => ({
          id: r.id,
          name: r.name,
          builtin: ['viewer', 'moderator', 'admin'].includes(r.id),
          editable: false,
          permissions: r.permissions,
          bindings: [],
          requireTwoFactor: false,
        })),
      }
      return opts
    }
    if (path === '/tokens' && method === 'POST') {
      const list = (body?.bindings ?? []) as { roleId: string; scope: Scope }[]
      if (!list.length || list.length > 10) throw new ApiError(400, 'bad_request', { field: 'bindings' })
      const days = Number(body?.expiresInDays ?? 0)
      if (days < 0 || days > 365) throw new ApiError(400, 'bad_request', { field: 'expiresInDays' })
      mustBeFresh(ctx)
      const name = String(body?.name ?? '').trim()
      if (!name || name.length > 64) throw new ApiError(400, 'bad_request', { field: 'name' })
      if (body?.service && !rbac.everywhere(ctx.meId, 'rbac.manage')) throw new ApiError(403, 'forbidden')
      if (list.some((b) => tokenForbidden(b.roleId))) throw new ApiError(409, 'token_role')
      const scopes = list.map((b) => rbac.checkBinding(me, b.roleId, b.scope))
      if (st.tokens.filter((t) => !t.revokedAt && t.ownerId === (body?.service ? '' : ctx.meId)).length >= 50)
        throw new ApiError(409, 'too_many_tokens')
      const t: MToken = {
        id: `t_${rid(8)}`,
        name,
        ownerId: body?.service ? '' : ctx.meId,
        createdBy: ctx.meId,
        createdAt: iso(),
        expiresAt: iso(Date.now() + (days || 90) * 86400000),
        lastUsedAt: null,
        revokedAt: null,
        bindings: list.map((b, i) => ({ id: st.nextBinding++, roleId: b.roleId, scope: scopes[i]! })),
      }
      st.tokens.push(t)
      save()
      rbac.log(
        me,
        'token.create',
        name,
        `id ${t.id}, expires ${t.expiresAt.slice(0, 10)}${body?.service ? ', service account' : ''}`,
      )
      return { token: `rct_${rid(43)}`, info: tokenBody(t) }
    }
    if ((m = path.match(/^\/tokens\/([^/]+)$/)) && method === 'DELETE') {
      const t = st.tokens.find((x) => x.id === m![1])
      if (!t || t.revokedAt || !mayRevoke(t)) throw new ApiError(404, 'not_found')
      t.revokedAt = iso()
      t.bindings = []
      save()
      rbac.log(me, 'token.revoke', t.name, `id ${t.id}`)
      return undefined
    }
    return NO_MATCH
  }
  /** deleting or disabling an account ends its tokens */
  const dropTokensOf = (userId: string) => {
    for (const t of st.tokens)
      if (t.ownerId === userId && !t.revokedAt) {
        t.revokedAt = iso()
        t.bindings = []
      }
    save()
  }
  return { afterPassword, newSessions, handlePublic, handle, dropTokensOf, has }
}
export type MockSecurity = ReturnType<typeof createSecurity>
