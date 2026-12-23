// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { createHttpTransport } from './http'
import { LogCursor } from '../lib/logCursor'
import { ApiError } from './transport'
import type { StreamHandle, StreamStatus, Transport } from './transport'
import type {
  AccessCheck, AccessTargets, ActionBody, AdminUser, AuditEntry, AuditQuery, AuthMe, Binding, CommandHelp, Ban, BanFilter, BanInput,
  GroupBinding, GroupBindingsAnswer, InviteInfo, InviteResult, LoginProviders, Provider, ProviderInput, ProvidersAnswer, TestLoginResult, LogLine, NewUserInput, PlayerBanInput, Role, RolesAnswer, RuntimeAction, Scope, SetupInput,
  ServerDetail, ServerInput, ServerSummary, Session, UpdateStatus,
  ConfigAnswer, ConfigApplied, ConfigCheck, ConfigStatus,
  ChatModerationInput, ChatModerationSettings, ChatReviewItem, ChatReviewList, ChatReviewView, ChatTestResult, ChatVerdict, EraseKind, ErasePreview, EraseResult, EraseStart,
  LoginOutcome, Security, SessionRow, TokenInfo, TokenInput, TokenOptions, TotpSetup,
} from './types'

export * from './types'
export { ApiError } from './transport'
export type { Paged, StreamHandle, StreamStatus, Transport } from './transport'
export { onUnauthorized, WRITE_HEADER } from './http'

let transport: Transport = createHttpTransport()

/** Swap the transport (mock mode, tests). */
export function setTransport(t: Transport) {
  transport = t
}

/** Called once from main.ts. The mock is only referenced behind a build-time constant. */
export async function initApi() {
  if (import.meta.env.VITE_MOCK === '1') {
    const { createMockTransport } = await import('../mock')
    transport = createMockTransport()
  }
}

/** the plain download of the UI-owned setup as YAML (a GET with the session cookie) */
export const configExportUrl = '/api/config/export'

export const isMock = import.meta.env.VITE_MOCK === '1'

const q = (params: Record<string, string | number | undefined>) => {
  const s = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') s.set(k, String(v))
  const out = s.toString()
  return out ? `?${out}` : ''
}
const enc = encodeURIComponent

/** limit (default 50, max 200) and offset of a list endpoint. */
export interface PageArgs { limit?: number; offset?: number }

export const api = {
  health: () => transport.request<{ ok: boolean; version: string; sourceUrl: string }>('GET', '/health'),
  login: (username: string, password: string) => transport.request<LoginOutcome | undefined>('POST', '/auth/login', { username, password }),
  /** the second step of a login: an authenticator code or a recovery code (the ticket is a cookie) */
  secondStep: (method: 'totp' | 'recovery', code: string) => transport.request<{ recoveryLeft?: number } | undefined>('POST', '/auth/2fa', { method, code }),
  secondStepPasskeyBegin: () => transport.request<unknown>('POST', '/auth/2fa/passkey/begin', {}),
  secondStepPasskeyFinish: (answer: unknown) => transport.request<void>('POST', '/auth/2fa/passkey/finish', answer),
  passkeyLoginBegin: () => transport.request<unknown>('POST', '/auth/passkey/begin', {}),
  passkeyLoginFinish: (answer: unknown) => transport.request<void>('POST', '/auth/passkey/finish', answer),

  security: () => transport.request<Security>('GET', '/account/security'),
  /** a fresh check: the password (an account without a second factor), a code, or a recovery code */
  /** where a signed-in provider account logs in at its provider again (a reauth); the server sends the browser back to `ret` */
  providerReauthUrl: (provider: string, ret: string) => `/api/auth/start?provider=${encodeURIComponent(provider)}&reauth=1&return=${encodeURIComponent(ret)}`,
  /** mock mode only: the provider login again */
  mockProviderReauth: () => transport.request<void>('POST', '/auth/mock-provider-reauth', {}),
  reauth: (method: 'password' | 'totp' | 'recovery', value: string) => transport.request<void>('POST', '/account/reauth', { method, value }),
  reauthPasskeyBegin: () => transport.request<unknown>('POST', '/account/reauth/passkey/begin', {}),
  reauthPasskeyFinish: (answer: unknown) => transport.request<void>('POST', '/account/reauth/passkey/finish', answer),
  totpBegin: () => transport.request<TotpSetup>('POST', '/account/totp', {}),
  totpConfirm: (code: string) => transport.request<{ recoveryCodes: string[] | null }>('POST', '/account/totp/confirm', { code }),
  totpRemove: () => transport.request<void>('DELETE', '/account/totp'),
  recoveryCodes: () => transport.request<{ recoveryCodes: string[] }>('POST', '/account/recovery-codes', {}),
  passkeyAddBegin: (name: string) => transport.request<unknown>('POST', '/account/passkeys/begin', { name }),
  passkeyAddFinish: (answer: unknown) => transport.request<{ id: number; recoveryCodes: string[] | null }>('POST', '/account/passkeys/finish', answer),
  passkeyRename: (id: number, name: string) => transport.request<void>('PATCH', `/account/passkeys/${id}`, { name }),
  passkeyRemove: (id: number) => transport.request<void>('DELETE', `/account/passkeys/${id}`),
  setPasskeyLogin: (enabled: boolean) => transport.request<void>('PUT', '/account/passkey-login', { enabled }),
  accountSessions: () => transport.request<SessionRow[]>('GET', '/account/sessions'),
  revokeSession: (id: string) => transport.request<void>('DELETE', `/account/sessions/${enc(id)}`),
  revokeOtherSessions: () => transport.request<void>('DELETE', '/account/sessions'),
  resetTwoFactor: (userId: string) => transport.request<void>('DELETE', `/users/${enc(userId)}/two-factor`),

  tokens: () => transport.request<TokenInfo[]>('GET', '/tokens'),
  tokenOptions: () => transport.request<TokenOptions>('GET', '/tokens/options'),
  createToken: (input: TokenInput) => transport.request<{ token: string; info: TokenInfo }>('POST', '/tokens', input),
  revokeToken: (id: string) => transport.request<void>('DELETE', `/tokens/${enc(id)}`),
  logout: () => transport.request<void>('POST', '/auth/logout'),
  me: () => transport.request<AuthMe>('GET', '/auth/me'),
  changePassword: (current: string, next: string) =>
    transport.request<{ revokedTokens: number } | undefined>('POST', '/auth/password', { current, next }), // undefined: no API token ended

  servers: () => transport.request<ServerSummary[]>('GET', '/servers'),
  createServer: (input: ServerInput) => transport.request<ServerSummary>('POST', '/servers', input),
  server: (id: string) => transport.request<ServerDetail>('GET', `/servers/${enc(id)}`),
  updateServer: (id: string, input: Partial<ServerInput>) =>
    transport.request<ServerSummary>('PATCH', `/servers/${enc(id)}`, input),
  deleteServer: (id: string) => transport.request<void>('DELETE', `/servers/${enc(id)}`),

  action: (id: string, body: ActionBody) =>
    transport.request<{ output: string }>('POST', `/servers/${enc(id)}/actions`, body),
  console: (id: string, command: string) =>
    transport.request<{ output: string }>('POST', `/servers/${enc(id)}/console`, { command }),
  commands: (id: string) => transport.request<{ commands: string[] }>('GET', `/servers/${enc(id)}/commands`),
  commandHelp: (id: string, cmd: string) =>
    transport.request<{ help: string }>('GET', `/servers/${enc(id)}/commands/${enc(cmd)}`),
  runtime: (id: string, action: RuntimeAction) =>
    transport.request<ServerSummary>('POST', `/servers/${enc(id)}/runtime`, { action }),
  commandsHelp: (id: string) =>
    transport.request<{ commands: CommandHelp[] }>('GET', `/servers/${enc(id)}/commands?help=1`),
  history: (id: string, query = '', page: PageArgs = {}) =>
    transport.requestPaged<Session>(`/servers/${enc(id)}/history${q({ q: query, limit: page.limit, offset: page.offset })}`),

  historyAll: (query = '', page: PageArgs = {}) =>
    transport.requestPaged<Session>(`/history${q({ q: query, limit: page.limit, offset: page.offset })}`),
  bans: (p: { q?: string; active?: BanFilter; serverId?: string } & PageArgs = {}) =>
    transport.requestPaged<Ban>(`/bans${q({ q: p.q, active: p.active, serverId: p.serverId, limit: p.limit, offset: p.offset })}`),
  createBan: (input: BanInput) => transport.request<Ban>('POST', '/bans', input),
  banPlayer: (id: string, playerId: string, input: PlayerBanInput) =>
    transport.request<Ban>('POST', `/servers/${enc(id)}/players/${enc(playerId)}/ban`, input),
  unban: (id: number) => transport.request<void>('DELETE', `/bans/${id}`),

  users: () => transport.request<AdminUser[]>('GET', '/users'),
  user: (id: string) => transport.request<AdminUser>('GET', `/users/${enc(id)}`),
  createUser: (input: NewUserInput) => transport.request<{ user: AdminUser; invite: InviteResult }>('POST', '/users', input),
  patchUser: (id: string, patch: { displayName?: string; disabled?: boolean }) => transport.request<AdminUser>('PATCH', `/users/${enc(id)}`, patch),
  deleteUser: (id: string) => transport.request<void>('DELETE', `/users/${enc(id)}`),
  inviteUser: (id: string) => transport.request<InviteResult>('POST', `/users/${enc(id)}/invite`),
  revokeInvite: (id: string) => transport.request<void>('DELETE', `/users/${enc(id)}/invite`),
  addBinding: (userId: string, b: { roleId: string; scope: Scope }) => transport.request<Binding>('POST', `/users/${enc(userId)}/bindings`, b),
  removeBinding: (id: number) => transport.request<void>('DELETE', `/bindings/${id}`),
  roles: () => transport.request<RolesAnswer>('GET', '/roles'),
  createRole: (input: { name: string; permissions: string[]; requireTwoFactor?: boolean }) => transport.request<Role>('POST', '/roles', input),
  patchRole: (id: string, input: { name?: string; permissions?: string[]; requireTwoFactor?: boolean }) => transport.request<Role>('PATCH', `/roles/${enc(id)}`, input),
  deleteRole: (id: string) => transport.request<void>('DELETE', `/roles/${enc(id)}`),
  accessCheck: (p: { user: string; server?: string; permission?: string }) =>
    transport.request<{ user: string; server: string; checks: AccessCheck[] }>('GET', `/access/check${q(p)}`),
  accessTargets: () => transport.request<AccessTargets>('GET', '/access/targets'),
  audit: (p: AuditQuery & PageArgs = {}) =>
    transport.requestPaged<AuditEntry>(`/audit${q({ actor: p.actor, server: p.server, action: p.action, from: p.from, to: p.to, limit: p.limit, offset: p.offset })}`),
  // public: the invite link and the first-run setup
  inviteLookup: (token: string) => transport.request<InviteInfo>('POST', '/invite/lookup', { token }),
  inviteAccept: (token: string, password: string) => transport.request<void>('POST', '/invite/accept', { token, password }),
  setupStatus: () => transport.request<{ required: boolean }>('GET', '/setup'),
  setup: (input: SetupInput) => transport.request<void>('POST', '/setup', input),

  // login providers: public list for the login page, admin routes, group bindings
  loginProviders: () => transport.request<LoginProviders>('GET', '/auth/providers'),
  providers: () => transport.request<ProvidersAnswer>('GET', '/providers'),
  createProvider: (input: ProviderInput) => transport.request<Provider>('POST', '/providers', input),
  patchProvider: (id: string, input: ProviderInput) => transport.request<Provider>('PATCH', `/providers/${enc(id)}`, input),
  deleteProvider: (id: string) => transport.request<void>('DELETE', `/providers/${enc(id)}`),
  testProvider: (id: string) => transport.request<{ url: string }>('POST', `/providers/${enc(id)}/test`),
  testResult: () => transport.request<TestLoginResult>('GET', '/providers/test-result'),
  setLocalLogin: (enabled: boolean) => transport.request<{ localLogin: boolean }>('PUT', '/auth/local-login', { enabled }),
  groupBindings: () => transport.request<GroupBindingsAnswer>('GET', '/group-bindings'),
  addGroupBinding: (b: { subject: string; roleId: string; scope: Scope }) => transport.request<GroupBinding>('POST', '/group-bindings', b),
  /** mock mode only: stands in for the round trip through a provider */
  mockProviderLogin: (provider: string, identity: string) => transport.request<void>('POST', '/auth/mock-provider-login', { provider, identity }),

  // configuration file (`config/export` is a download, not a JSON request: see exportUrl)
  config: () => transport.request<ConfigAnswer>('GET', '/config'),
  validateConfig: (content: string) => transport.request<ConfigCheck>('POST', '/config/validate', { content }),
  applyConfig: (content: string) => transport.request<ConfigApplied>('PUT', '/config', { content }),
  reloadConfig: () => transport.request<{ status: ConfigStatus }>('POST', '/config/reload', {}),
  configHostMode: () => transport.request<{ status: ConfigStatus }>('POST', '/config/host-mode', {}),
  setRetention: (days: number) => transport.request<{ retentionDays: number }>('PUT', '/config/retention', { days }),
  /** mock mode only: the YAML text (a real browser downloads the link `configExportUrl`) */
  mockConfigExport: () => transport.request<{ text: string }>('GET', '/config/export'),

  // chat moderation: the settings (settings.manage), the messages to decide on (chat.review)
  chatSettings: () => transport.request<ChatModerationSettings>('GET', '/chat-moderation'),
  /** `key` absent keeps the stored key, "" removes it: send it only when the person typed one */
  saveChatSettings: (input: ChatModerationInput) => transport.request<ChatModerationSettings>('PUT', '/chat-moderation', input),
  testChatService: (input: { url?: string; key?: string } = {}) => transport.request<ChatTestResult>('POST', '/chat-moderation/test', input),
  resendChatDeletions: (since: string) => transport.request<{ count: number }>('POST', '/chat-moderation/resend', { since }),
  /** the deletions the service refused go out again */
  resendRefusedChatDeletions: () => transport.request<{ count: number }>('POST', '/chat-moderation/resend', { refused: true }),
  discardChatChecks: () => transport.request<{ count: number }>('POST', '/chat-moderation/discard', {}),
  /** an object (items, total, open), not a bare array */
  chatReviews: (p: { view?: ChatReviewView; server?: string } & PageArgs = {}) => transport.request<ChatReviewList>('GET', `/chat-reviews${q({ view: p.view, server: p.server, limit: p.limit, offset: p.offset })}`),
  chatVerdict: (serverId: string, check: string, verdict: ChatVerdict) => transport.request<ChatReviewItem>('PUT', `/servers/${enc(serverId)}/chat-reviews/${enc(check)}`, { verdict }),
  // removing a person's data (players.erase)
  erasePreview: (start: EraseStart, picks?: { kind: EraseKind; value: string }[]) => transport.request<ErasePreview>('POST', '/players/erase/preview', { ...start, ...(picks ? { picks } : {}) }),
  erase: (start: EraseStart, picks: { kind: EraseKind; value: string }[], bans: boolean, token: string) => transport.request<EraseResult>('POST', '/players/erase', { ...start, picks, bans, token }),

  updates: () => transport.request<UpdateStatus>('GET', '/updates'),
  checkUpdates: () => transport.request<UpdateStatus>('POST', '/updates/check'),
}

export interface EventsHandlers {
  onList: (list: ServerSummary[]) => void
  onServer: (s: ServerSummary) => void
  onRemoved: (id: string) => void
  /** only while a server is selected (setServer) */
  onDetail: (d: ServerDetail) => void
  onLine: (l: LogLine) => void
  /** the numbering of the selected server's log started again (docs/api.md, `epoch`): clear the lines, new ones follow */
  onReset?: () => void
  /** the selected server does not exist any more (a reconnect met 404): the stream goes on without it */
  onGone?: (id: string) => void
  onStatus: (s: StreamStatus) => void
}

export interface EventsHandle extends StreamHandle {
  /** Select the server whose detail and log the stream also carries (null = none). Reconnects. */
  setServer(id: string | null): void
  /** Close the connection and keep the place in the log; nothing reopens it but `resume`. */
  suspend(): void
  /** Close what is open and open the stream again: the list and the detail come fresh, the log goes on after the last line seen. */
  resume(): void
}

/**
 * The tab's one stream (GET /api/events): fleet changes, plus the detail and
 * log lines of the selected server. A browser allows 6 connections per host
 * on HTTP/1.1, so a tab must not open more than this one.
 */
export function streamEvents(h: EventsHandlers, server: string | null = null): EventsHandle {
  let current = server
  const cursor = new LogCursor() // where the log of `current` stands; a reconnect resumes after it
  let inner: StreamHandle | null = null
  let closed = false
  let suspended = false
  const open = () => {
    inner = transport.stream('/events', {
      on: {
        servers: (d) => h.onList(d as ServerSummary[]),
        server: (d) => h.onServer(d as ServerSummary),
        removed: (d) => h.onRemoved((d as { id: string }).id),
        detail: (d) => h.onDetail(d as ServerDetail),
        epoch: (d) => { if (cursor.setEpoch(String((d as { epoch?: string }).epoch ?? ''))) h.onReset?.() },
        line: (d) => {
          const l = d as LogLine
          if (cursor.accept(l.seq)) h.onLine(l)
        },
      },
      onStatus: h.onStatus,
      resolvePath: () => `/events${current ? `?server=${enc(current)}${cursor.query()}` : ''}`,
      // the browser hides the status of a failed stream: a server that was deleted meanwhile answers 404 forever, so ask
      // once and go on without it (the fleet stream says `removed` otherwise)
      beforeRetry: async () => {
        const id = current
        if (!id) return
        try { await transport.request('GET', `/servers/${enc(id)}`) } catch (e) {
          if (e instanceof ApiError && e.status === 404 && current === id) { current = null; cursor.reset(); h.onGone?.(id) }
        }
      },
    })
  }
  open()
  return {
    setServer(id) {
      if (closed || id === current) return
      current = id
      cursor.reset()
      inner?.close()
      inner = null
      if (!suspended) open()
    },
    suspend() {
      if (closed) return
      suspended = true
      inner?.close()
      inner = null
    },
    resume() {
      if (closed) return
      suspended = false
      inner?.close()
      open()
    },
    close() {
      closed = true
      inner?.close()
    },
  }
}
