// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The configuration file in mock mode (docs/api.md "Configuration file"): status, a small line-precise validator, the
// stored text, retention and the YAML export. Applying a file only stores it: the objects it names are not created
// (the demo seeds locked objects in ./rbac instead).
import { ApiError } from '../api/transport'
import type { ConfigAnswer, ConfigChange, ConfigPending, ConfigProblem, ConfigStatus, Scope } from '../api/types'
import { CATALOGUE } from './rbac'

const KEY = 'panel.mock.config'
const FLAG_KEY = 'panel.mock.configmode'
export const MOCK_CONFIG_PATH = '/etc/rcon-commander/config.yaml'
export type ConfigMode = 'ui' | 'flag'

/** `?config=flag` shows the read-only `-config` state (kept for the tab, like `?as=`); `?config=ui` goes back. */
export function configMode(forced?: ConfigMode): ConfigMode {
  if (forced) return forced
  try {
    const q = new URLSearchParams(location.search).get('config')
    if (q === 'flag' || q === 'ui') sessionStorage.setItem(FLAG_KEY, q)
    return sessionStorage.getItem(FLAG_KEY) === 'flag' ? 'flag' : 'ui'
  } catch {
    return 'ui'
  }
}

export const SAMPLE_UI = `# Set in the UI: roles, bindings, providers and server tags that this file owns.
version: 1
roles:
  - name: Event moderator
    permissions:
      - servers.view
      - log.view
      - players.kick
      - players.mute
bindings:
  - role: Event moderator
    user: events
    scope:
      kind: tags
      tags: [night]
providers:
  - id: authentik
    kind: oidc
    name: Authentik
    issuer: https://auth.example.org/application/o/commander/
    clientId: commander
    clientSecretFile: secrets/authentik.secret
`

/** the file of the \`-config\` demo: the last good version; the newer one (below in \`error\`) was refused */
export const SAMPLE_FLAG = `version: 1
roles:
  - name: Event moderator
    permissions: [servers.view, log.view, players.kick, players.mute]
bindings:
  - role: Event moderator
    user: events
    scope: { kind: tags, tags: [night] }
serverTags:
  - server: "Firestorm EU #1"
    tags: [eu, ranked]
settings:
  identifierRetentionDays: 90
  localLogin: true
`

const PERMS = new Set(CATALOGUE.map((c) => c.permission))
const fnv = (s: string) => {
  let h = 0x811c9dc5
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  return (h >>> 0).toString(16).padStart(8, '0')
}

export interface Checked {
  problems: ConfigProblem[]
  changes: ConfigChange[]
  pending: ConfigPending[]
  warnings: ConfigProblem[]
}
export interface CheckDeps {
  userExists: (name: string) => boolean
  serverExists: (name: string) => boolean
}

const SECTIONS = ['version', 'roles', 'bindings', 'providers', 'serverTags', 'settings']
const SETTINGS = ['localLogin', 'identifierRetentionDays', 'publicUrl']
const unq = (v: string) => {
  const t = v.trim(),
    m = /^(['"])(.*?)\1(?:\s+#.*)?$/.exec(t)
  return m ? m[2]! : t.replace(/\s+#.*$/, '')
}

/**
 * A line-precise check of a file for the demo: not the real parser, but it reports what the real one does on the same
 * mistakes with the same `line:column` (1-based). `fromUpload`: the file is uploaded through the UI, so `${ENV}`
 * secrets are refused like the backend does.
 */
export function checkConfig(text: string, deps: CheckDeps, fromUpload = true): Checked {
  const out: Checked = { problems: [], changes: [], pending: [], warnings: [] }
  const add = (line: number, column: number, code: string, message: string, hint?: string, path?: string) =>
    out.problems.push({ line, column, code, message, ...(hint ? { hint } : {}), ...(path ? { path } : {}) })
  const lines = text.split(/\r\n|\n|\r/)
  if (!lines.some((l) => l.trim() && !l.trim().startsWith('#'))) {
    add(1, 1, 'empty', 'the file is empty', 'Start with "version: 1".')
    return out
  }
  let version: number | null = null
  let section = ''
  interface Entry {
    section: string
    line: number
    keys: Record<string, string>
    at: Record<string, [number, number]>
  }
  let entry: Entry | null = null
  const entries: Entry[] = []
  lines.forEach((raw, i) => {
    const ln = i + 1
    const tab = raw.search(/^\s*\t/)
    if (tab === 0) {
      add(
        ln,
        raw.indexOf('\t') + 1,
        'yaml',
        'found a tab character: YAML indents with spaces',
        'Replace the tab by spaces.',
      )
      return
    }
    if (!raw.trim() || raw.trim().startsWith('#')) return
    const top = /^([A-Za-z][A-Za-z0-9_]*):(?:\s+(.*))?$/.exec(raw)
    if (top) {
      section = top[1]!
      entry = null
      if (!SECTIONS.includes(section)) {
        add(ln, 1, 'unknown_key', `unknown key "${section}"`, `Known keys: ${SECTIONS.join(', ')}.`)
        return
      }
      if (section === 'version') {
        const vcol = top[2] ? raw.indexOf(top[2], raw.indexOf(':')) + 1 : raw.length + 1
        version = Number(unq(top[2] ?? ''))
        if (version !== 1)
          add(
            ln,
            vcol,
            'version',
            `version must be 1, not "${unq(top[2] ?? '')}"`,
            'This commander reads format version 1.',
          )
      }
      return
    }
    const item = /^(\s*)-\s+(.*)$/.exec(raw)
    const inline = item ? item[2]! : raw.trim()
    const base = item ? item[1]!.length + 3 : raw.length - raw.trimStart().length + 1
    if (item && section !== 'settings') {
      // a list item that is a bare word (a permission or a tag) belongs to the entry above; a "key:" item starts an entry
      if (!/^[A-Za-z][A-Za-z0-9_]*:/.test(inline)) {
        const name = unq(inline)
        if (/^[a-z_]+\.[a-z_]+$/.test(name) && !PERMS.has(name))
          add(
            ln,
            base,
            'unknown_permission',
            `unknown permission "${name}"`,
            'See the list of permissions in docs/config.md.',
          )
        return
      }
      entry = { section, line: ln, keys: {}, at: {} }
      entries.push(entry)
    }
    const kv = /^([A-Za-z][A-Za-z0-9_]*):\s*(.*)$/.exec(inline)
    if (!kv) return
    const key = kv[1]!,
      value = kv[2]!
    const vcol = base + inline.indexOf(value, key.length + 1)
    if (entry && section !== 'settings') {
      entry.keys[key] = unq(value)
      entry.at[key] = [ln, vcol]
    }
    if (section === 'settings' && !SETTINGS.includes(key))
      add(ln, base, 'unknown_key', `unknown setting "${key}"`, `Settings: ${SETTINGS.join(', ')}.`)
    if (key === 'publicUrl' && fromUpload)
      add(
        ln,
        vcol,
        'public_url_upload',
        'a file set in the UI cannot set the public URL',
        'The public URL decides where logins are sent: put it in a file on disk (-config), or start with -public-url.',
        'settings.publicUrl',
      )
    else if (key === 'publicUrl')
      out.warnings.push({
        line: ln,
        column: base,
        code: 'public_url_restart',
        message: 'publicUrl is only read at start; a change needs a restart.',
      })
    if (section === 'settings' && key !== 'publicUrl' && SETTINGS.includes(key))
      out.changes.push({ kind: 'setting', action: 'update', name: key })
    if (key === 'clientSecret') {
      if (!/^\$\{[A-Z0-9_]+\}$/.test(unq(value)))
        add(
          ln,
          vcol,
          'inline_secret',
          'a client secret must not be written in the file',
          'Put it into a file and use clientSecretFile, or reference an environment variable as ${NAME}.',
        )
      else if (fromUpload)
        add(
          ln,
          vcol,
          'secret_env_upload',
          'environment references are not allowed in a file uploaded through the UI',
          'Use clientSecretFile with a file below the secrets directory.',
        )
    }
    if (key === 'permissions' && value.startsWith('[')) {
      for (const m of value.matchAll(/[A-Za-z_]+\.[A-Za-z_]+/g))
        if (!PERMS.has(m[0]))
          add(
            ln,
            vcol + m.index!,
            'unknown_permission',
            `unknown permission "${m[0]}"`,
            'See the list of permissions in docs/config.md.',
          )
    }
    // the user and server names an entry waits for
    // (a file set in the UI names only what exists; a file on disk may wait for it)
    if (key === 'user' && !deps.userExists(unq(value))) {
      if (fromUpload)
        add(
          ln,
          vcol,
          'unknown_user',
          `the user "${unq(value)}" does not exist: create the user first`,
          'A file set in the UI names only accounts that exist; a file on disk may wait for one.',
        )
      else out.pending.push({ kind: 'user', name: unq(value), line: ln, column: vcol })
    }
    if (key === 'server' && !deps.serverExists(unq(value))) {
      if (fromUpload)
        add(
          ln,
          vcol,
          'unknown_server',
          `no server is named "${unq(value)}": create the server first`,
          'A file set in the UI names only servers that exist; a file on disk may wait for a server.',
        )
      else out.pending.push({ kind: 'server', name: unq(value), line: ln, column: vcol })
    }
  })
  if (!out.problems.some((p) => p.code === 'version') && version === null)
    add(1, 1, 'version_missing', 'version is required', 'Add "version: 1" as the first line.')
  for (const e of entries) {
    const k = e.keys
    const kind = (
      { roles: 'role', bindings: 'binding', providers: 'provider', serverTags: 'tags' } as Record<string, string>
    )[e.section]
    if (!kind) continue
    const name = k.name ?? k.id ?? k.server ?? [k.role, k.user ?? k.group ?? k.discordRole].filter(Boolean).join(' / ')
    if (!name) {
      add(
        e.line,
        1,
        'missing',
        `an entry of "${e.section}" has no ${e.section === 'bindings' ? 'role' : e.section === 'serverTags' ? 'server' : 'name'}`,
      )
      continue
    }
    const file = k.clientSecretFile
    if (fromUpload && e.section === 'providers' && file && file !== `secrets/${k.id}.secret`) {
      const [l, c] = e.at.clientSecretFile!
      add(
        l,
        c,
        'secret_file_provider',
        `a file set in the UI may name only secrets/${k.id}.secret for the provider "${k.id}"`,
        'The host puts the secret there; every provider has its own file.',
        'providers.clientSecretFile',
      )
    }
    out.changes.push({ kind, action: k.adopt === 'true' ? 'adopt' : 'create', name })
  }
  if (out.problems.length) {
    out.changes = []
    out.pending = []
    out.warnings = []
  }
  out.problems.sort((a, b) => a.line - b.line || a.column - b.column)
  return out
}

interface Stored {
  content: string
  appliedAt: string
  trigger: string
  changes: number
  hash: string
  retentionDays: number
  checkedAt: string
}
export interface ConfigDeps {
  deps: CheckDeps
  /** the roles, bindings and providers the UI owns, and the servers with the tags that are not locked */
  snapshot: () => {
    roles: { name: string; permissions: string[]; requireTwoFactor: boolean }[]
    bindings: { user: string; group: string; role: string; scope: Scope }[]
    providers: {
      id: string
      kind: string
      name: string
      enabled: boolean
      issuer: string
      clientId: string
      scopes: string[]
      groupClaim: string
      guildId: string
    }[]
  }
  serverTags: () => { name: string; tags: string[] }[]
  managedCounts: () => { roles: number; bindings: number; providers: number }
  tagsManagedCount: () => number
  needAdmin: () => void
  mode: ConfigMode
}

export function createConfig(d: ConfigDeps) {
  const flag = d.mode === 'flag'
  const iso = (t = Date.now()) => new Date(t).toISOString()
  const initial = (): Stored =>
    flag
      ? {
          content: SAMPLE_FLAG,
          appliedAt: iso(Date.now() - 3 * 3600000),
          trigger: 'start',
          changes: 6,
          hash: fnv(SAMPLE_FLAG).repeat(2),
          retentionDays: 90,
          checkedAt: iso(Date.now() - 20000),
        }
      : {
          content: SAMPLE_UI,
          appliedAt: iso(Date.now() - 26 * 3600000),
          trigger: 'upload',
          changes: 3,
          hash: fnv(SAMPLE_UI).repeat(2),
          retentionDays: 0,
          checkedAt: iso(Date.now() - 26 * 3600000),
        }
  let st: Stored = (() => {
    if (flag) return initial()
    try {
      const raw = localStorage.getItem(KEY)
      if (raw) return JSON.parse(raw) as Stored
    } catch {
      /* none */
    }
    return initial()
  })()
  let pending: ConfigPending[] = flag ? checkConfig(st.content, d.deps, false).pending : []
  let hostMode = false // a Super admin switched the stored upload to host authority (this session only)
  const save = () => {
    if (!flag)
      try {
        localStorage.setItem(KEY, JSON.stringify(st))
      } catch {
        /* private mode */
      }
  }
  const owned = flag ? ['localLogin', 'identifierRetentionDays'] : []
  // the last file the host wrote was refused (the demo of the error panel): the one above keeps running
  const error = flag
    ? {
        at: iso(Date.now() - 9 * 60000),
        trigger: 'file change',
        problems: [
          {
            line: 12,
            column: 7,
            code: 'unknown_permission',
            message: 'unknown permission "players.ban_all"',
            hint: 'See the list of permissions in docs/config.md.',
            path: 'roles[0].permissions[2]',
          },
          {
            line: 19,
            column: 14,
            code: 'inline_secret',
            message: 'a client secret must not be written in the file',
            hint: 'Put it into a file and use clientSecretFile, or reference an environment variable as ${NAME}.',
            path: 'providers[0].clientSecret',
          },
        ] as ConfigProblem[],
      }
    : null
  const status = (): ConfigStatus => ({
    source: flag ? 'flag' : st.content ? 'ui' : 'none',
    ...(flag ? { path: MOCK_CONFIG_PATH } : {}),
    readOnly: flag,
    uploaded: !flag && !!st.content && !hostMode,
    hash: st.content ? st.hash : undefined,
    appliedAt: st.content ? st.appliedAt : null,
    checkedAt: st.checkedAt,
    trigger: st.content ? st.trigger : undefined,
    changes: st.changes,
    pending,
    warnings: flag
      ? [
          {
            line: 15,
            column: 3,
            code: 'public_url_restart',
            message: 'publicUrl is only read at start; a change needs a restart.',
          },
        ]
      : [],
    error,
  })
  const answer = (): ConfigAnswer => {
    const m = d.managedCounts()
    return {
      status: status(),
      content: st.content || null,
      retentionDays: st.retentionDays,
      owned,
      managed: { roles: m.roles, bindings: m.bindings, providers: m.providers, serverTags: d.tagsManagedCount() },
      version: 1,
    }
  }
  const check = (content: unknown): Checked => {
    if (typeof content !== 'string') throw new ApiError(400, 'bad_request')
    if (new TextEncoder().encode(content).length > 256 * 1024) throw new ApiError(400, 'bad_request')
    return checkConfig(content, d.deps)
  }
  const NO = Symbol.for('mock.no-match')

  function handle(method: string, path: string, body: any): unknown {
    if (!path.startsWith('/config')) return NO
    d.needAdmin()
    if (path === '/config' && method === 'GET') return answer()
    if (path === '/config/validate' && method === 'POST') {
      const r = check(body?.content)
      return {
        ok: r.problems.length === 0,
        problems: r.problems,
        changes: r.changes,
        pending: r.pending,
        warnings: r.warnings,
      }
    }
    if (path === '/config' && method === 'PUT') {
      if (flag) throw new ApiError(409, 'config_readonly')
      const r = check(body?.content)
      if (r.problems.length)
        throw new ApiError(422, 'config_invalid', {}, { error: { code: 'config_invalid' }, problems: r.problems })
      st = {
        ...st,
        content: body.content,
        appliedAt: iso(),
        checkedAt: iso(),
        trigger: 'upload',
        changes: r.changes.length,
        hash: fnv(body.content).repeat(2),
      }
      pending = r.pending
      hostMode = false
      save()
      return { changes: r.changes, pending: r.pending, warnings: r.warnings, status: status() }
    }
    if (path === '/config/reload' && method === 'POST') {
      if (!st.content) throw new ApiError(409, 'config_none')
      st = { ...st, checkedAt: iso() }
      save()
      return { status: status() }
    }
    if (path === '/config/host-mode' && method === 'POST') {
      if (flag || !st.content || hostMode) throw new ApiError(409, 'config_not_uploaded')
      hostMode = true
      st = { ...st, checkedAt: iso(), trigger: 'host mode' }
      save()
      return { status: status() }
    }
    if (path === '/config/export' && method === 'GET') return { text: exportYaml(d.snapshot(), d.serverTags()) }
    if (path === '/config/retention' && method === 'PUT') {
      if (owned.includes('identifierRetentionDays')) throw new ApiError(409, 'managed_by_config', { object: 'setting' })
      const days = body?.days
      if (!Number.isInteger(days) || days < 0 || days > 3650) throw new ApiError(400, 'bad_request', { field: 'days' })
      st = { ...st, retentionDays: days }
      save()
      return { retentionDays: days }
    }
    throw new ApiError(404, 'not_found')
  }
  return { handle, owns: (setting: string) => owned.includes(setting), NO }
}

const q = (s: string) =>
  /^[A-Za-z0-9_./#-][A-Za-z0-9 _./#-]*$/.test(s) && !/^(true|false|null|\d+)$/i.test(s) ? s : JSON.stringify(s)
const scopeYaml = (s: Scope, pad: string): string =>
  s.kind === 'all'
    ? `${pad}scope: { kind: all }\n`
    : `${pad}scope:\n${pad}  kind: ${s.kind}\n${pad}  ${s.kind === 'servers' ? 'servers' : 'tags'}: [${(s.kind === 'servers' ? s.servers : s.tags)?.map(q).join(', ') ?? ''}]\n`

/** What the UI owns as a file in the file format, every entry with `adopt: true`, secrets as placeholders. */
export function exportYaml(s: ReturnType<ConfigDeps['snapshot']>, tags: { name: string; tags: string[] }[]): string {
  let o = `# Exported from the Firestorm RCON Commander: what was set up in the UI, in the format of the configuration file.
# Every entry carries adopt: true, so loading this file takes the objects over (they become read-only in the UI).
# Secrets are not exported: put each client secret into the file named by clientSecretFile (relative to this file).
# Users are not part of the format: bindings name users that must exist.
version: 1
`
  if (s.roles.length) {
    o += 'roles:\n'
    for (const r of s.roles)
      o += `  - name: ${q(r.name)}\n    adopt: true\n    permissions: [${r.permissions.join(', ')}]\n${r.requireTwoFactor ? '    requireTwoFactor: true\n' : ''}`
  }
  const bs = s.bindings.filter((b) => b.user || b.group)
  if (bs.length) {
    o += 'bindings:\n'
    for (const b of bs)
      o += `  - role: ${q(b.role)}\n    adopt: true\n    ${b.user ? `user: ${q(b.user)}` : `group: ${q(b.group.replace(/^group:/, ''))}`}\n${scopeYaml(b.scope, '    ')}`
  }
  if (s.providers.length) {
    o += 'providers:\n'
    for (const p of s.providers) {
      o += `  - id: ${p.id}\n    adopt: true\n    kind: ${p.kind}\n    name: ${q(p.name)}\n    enabled: ${p.enabled}\n    clientId: ${q(p.clientId)}\n    clientSecretFile: secrets/${p.id}.secret\n`
      if (p.kind === 'oidc')
        o += `    issuer: ${p.issuer}\n    scopes: [${p.scopes.join(', ')}]\n    groupClaim: ${p.groupClaim}\n`
      else o += `    guildId: "${p.guildId}"\n`
    }
  }
  const ts = tags.filter((t) => t.tags.length)
  if (ts.length) {
    o += 'serverTags:\n'
    for (const t of ts) o += `  - server: ${q(t.name)}\n    adopt: true\n    tags: [${t.tags.join(', ')}]\n`
  }
  return o
}
