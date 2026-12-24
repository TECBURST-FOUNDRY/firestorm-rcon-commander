// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Types mirror docs/api.md exactly. Change both together.

export type ServerState = 'online' | 'connecting' | 'offline' | 'auth_failed'
export type RuntimeKind = 'none' | 'systemd' // 'docker' is future work
export type ServiceState = 'active' | 'inactive' | 'failed' | 'activating' | 'updating' | 'unknown'
export type Team = 'GDI' | 'Nod' | 'Spectator' | (string & {})

export interface PendingAction {
  kind: 'restart' | 'update'
  when: 'empty'
  since: string
}

export interface ServerSummary {
  id: string
  name: string
  serverName: string
  state: ServerState
  host: string
  rconPort: number
  gamePort: number | null
  map: string
  players: number
  maxPlayers: number
  bots: number
  build: number | null
  versionName: string
  updateAvailable: boolean
  service: ServiceState
  runtime: RuntimeKind
  pending: PendingAction | null
  tags: string[]
  /** the configuration file owns the tags of this server */
  tagsManaged?: boolean
}

/** Opaque keys of a person's identifiers (sent instead of the values without players.view_identifiers); a missing key = unknown. */
export interface IdKeys { ip?: string; hwid?: string; uuid?: string; steamId?: string }

export interface Player {
  id: string
  name: string
  team: Team
  ping: number
  score: number
  kills: number
  deaths: number
  credits: number
  admin: boolean
  muted: boolean
  bot: boolean
  ip: string
  hwid: string
  steamId: string
  uuid: string
  keys?: IdKeys
  joinedAt: string | null
}

export interface ServerConfig {
  name: string
  host: string
  rconPort: number
  gamePort: number | null
  passwordSet: boolean
  runtime: RuntimeKind
  unit: string
  userUnit: boolean
  updateCommand: string
  /** true when there is one, also when the command itself is hidden (no servers.update_command) */
  updateCommandSet?: boolean
  autoUpdateWhenEmpty: boolean
  tags: string[]
}

export interface ServerInput extends Omit<ServerConfig, 'passwordSet'> {
  password?: string
  passwordFile?: string
}

export interface ServerDetail extends ServerSummary {
  game: Record<string, string>
  info: Record<string, string>
  rotation: string[]
  playerList: Player[]
  config: ServerConfig
}

export interface LogLine {
  seq: number
  ts: string
  kind: string
  text: string
  actor?: string
  /** the id of the chat moderation check of a player's message (only while the feature is on and the message was taken in) */
  chatId?: string
}

export interface Ban {
  id: number
  name: string
  hwid: string
  steamId: string
  uuid: string
  ip: string
  /**
   * Which identifiers the ban holds, sent instead of the values (and without any key) when the
   * account lacks players.view_identifiers on the reach and on the servers the values came from.
   */
  known?: { ip?: boolean; hwid?: boolean; uuid?: boolean; steamId?: boolean }
  matchIp: boolean
  reason: string
  reach: BanReach
  /** reach server: its id, else null */
  serverId: string | null
  /** reach tags; tags that only servers out of the reader's sight carry are counted in hiddenTags */
  tags: string[]
  hiddenTags?: number
  createdBy: string
  liftedBy: string
  /** the caller has bans.lift on the whole reach */
  canLift: boolean
  createdAt: string
  expiresAt: string | null
  active: boolean
  liftedAt: string | null
  hits: number
  lastHitAt: string | null
}

export type BanReach = 'server' | 'tags' | 'all'

export interface Session {
  /** names the session in POST /api/bans (sessionId) */
  id: number
  serverId: string
  playerId: string
  name: string
  team: string
  ip: string
  hwid: string
  uuid: string
  steamId: string
  keys?: IdKeys
  joinedAt: string
  leftAt: string | null
}

export interface UpdateStatus {
  latest: { build: number; name: string; checkedAt: string } | null
  error: string | null
  servers: { id: string; build: number | null; outdated: boolean }[]
}

export type PlayerAction =
  | 'kick' | 'forcekick' | 'mute' | 'unmute' | 'kill' | 'team'
  | 'spectate' | 'unspectate' | 'warn' | 'message' | 'adminmessage' | 'makeadmin' | 'revokeadmin'
export type ServerAction = 'announce' | 'say' | 'changemap' | 'endmap' | 'swapteams'
export type RuntimeAction =
  | 'start' | 'stop' | 'restart' | 'restart_when_empty' | 'update_when_empty' | 'cancel_pending'

export interface ActionBody {
  action: PlayerAction | ServerAction
  playerId?: string
  text?: string
  /** what the dialog showed of the player; the server answers 409 player_changed when the number is someone else's now */
  playerName?: string
  playerJoinedAt?: string
  /** tell the players on every server where the account may speak to everyone (chat.send) */
  announce?: boolean
}

export interface BanInput {
  name?: string
  hwid?: string
  steamId?: string
  uuid?: string
  ip?: string
  matchIp?: boolean
  reason: string
  serverId?: string
  reach?: BanReach
  tags?: string[]
  durationMinutes?: number
  /** ban by a history session: the server resolves the identifiers (no values needed) */
  sessionId?: number
  identifiers?: BanIdentifier[]
  /** keys of other identifiers of the same person; each becomes one more ban */
  aliasKeys?: { hwid?: string; steamId?: string; uuid?: string }[]
  /** other history sessions of the same person (with sessionId); each becomes one more ban, sourced from its server */
  aliasSessions?: number[]
  /** tell the players on every server where the account may speak to everyone (chat.send) */
  announce?: boolean
}

export type BanIdentifier = 'hwid' | 'steamId' | 'uuid' | 'ip'

export interface PlayerBanInput {
  /** What the ban stores and matches on; absent = the backend default. */
  identifiers?: BanIdentifier[]
  reason: string
  durationMinutes?: number
  reach?: BanReach
  tags?: string[]
  matchIp?: boolean
  /** what the dialog showed of the player (see ActionBody) */
  playerName?: string
  playerJoinedAt?: string
  /** tell the players on every server where the account may speak to everyone (chat.send) */
  announce?: boolean
}

export type BanFilter = 'true' | 'false' | 'all'

export interface AuthMe {
  user: string
  userId: string
  displayName: string
  initialPassword: boolean
  /** global-only permissions held through a scope-all binding */
  globalPermissions: string[]
  /** scopable permissions held on every server (a scope-all binding): what creating a server checks */
  allPermissions: string[]
  /** visible server id -> scopable permissions on it */
  servers: Record<string, string[]>
  /** what ban reach the user may offer: all servers, and tags whose servers (whole fleet) all lie in the ban scope */
  /** the login provider of the account ("local" = password) */
  provider: string
  /** a provider account that holds no grant yet: the UI shows "No access yet" */
  waiting: boolean
  /** "enrol": a login that must still enrol a second factor; it can use the security page and nothing else */
  stage: 'full' | 'enrol'
  /** the account has a second factor / a role it holds requires one / it is the break-glass admin (exempt, but should have one) */
  twoFactor: boolean
  twoFactorRequired: boolean
  breakGlass: boolean
  /** the request came with an API token */
  token: boolean
  ban: {
    all: boolean
    tags: { tag: string; servers: number }[]
    /** where identifier values may be typed into a ban (players.view_identifiers on the whole reach); a server reach follows `servers` */
    typed: { all: boolean; tags: string[] }
  }
  /** the chat moderation has a page for this account (switched on, or flagged messages wait) */
  chatModeration: boolean
}

export const ERROR_CODES = [
  'unauthorized', 'invalid_credentials', 'forbidden', 'bad_request', 'not_found', 'invalid_password',
  'too_many_attempts', 'too_many_requests', 'too_many_streams', 'rcon_not_connected', 'rcon_timeout', 'rcon_error',
  'invalid_player', 'invalid_map', 'missing_text', 'unknown_action', 'player_changed', 'server_busy',
  'runtime_unavailable', 'runtime_failed', 'server_name_taken', 'invalid_server',
  'ban_not_found', 'no_identifier', 'internal',
  'invalid_code', 'two_factor_expired', 'two_factor_required', 'reauth_required', 'totp_active', 'no_public_url', 'no_passkey', 'too_many_passkeys', 'invalid_passkey', 'passkey_exists', 'no_second_factor', 'reauth_method', 'second_factor_locked', 'token_role', 'too_many_tokens', 'conflict',
  'managed_by_config', 'config_invalid', 'config_readonly', 'config_none',
  'user_taken', 'user_disabled', 'provider_user', 'provider_id_taken', 'provider_name_taken', 'issuer_locked', 'public_url_required', 'role_name_taken', 'role_in_use', 'lockout', 'role_builtin', 'invite_invalid', 'invalid_setup_code',
  'key_needed', 'deletions_pending', 'service_in_use', 'incomplete', 'off', 'check_not_found', 'changed', 'player_online', 'too_many', 'outcome_unknown',
] as const
export type ErrorCode = (typeof ERROR_CODES)[number]

/** A command with the game's help split into description and syntax (GET /commands?help=1). */
export interface CommandHelp {
  name: string
  help: string
  syntax: string
}

// ---- users, roles, access, audit (docs/api.md "Users, invites and first-run setup") ----

export type ScopeKind = 'all' | 'servers' | 'tags'
export interface Scope { kind: ScopeKind; servers?: string[]; tags?: string[] }
export interface Binding {
  id: number
  roleId: string
  roleName: string
  scope: Scope
  /** servers it covers now */
  appliesTo: number
  /** server ids that do not exist and tags no server carries */
  unknown: string[]
  /** a scoped binding that covers no server: it does nothing */
  inert: boolean
  /** the configuration file owns this binding: it cannot be removed here */
  managed?: boolean
}
export type UserStatus = 'active' | 'disabled' | 'invited' | 'waiting'
export interface AdminUser {
  id: string
  username: string
  displayName: string
  status: UserStatus
  provider: string
  createdAt: string
  lastLoginAt: string | null
  bindings: Binding[]
  /** provider groups and Discord roles the account holds now (rbac.manage readers) */
  groups: string[]
  pendingInvite: { expiresAt: string; createdBy: string } | null
  twoFactor: boolean
  twoFactorRequired: boolean
  /** authenticator codes are locked until then (too many wrong answers); null = not locked */
  twoFactorLockedUntil: string | null
}
export interface InviteResult { token: string; expiresAt: string }
export interface NewUserInput {
  username: string
  displayName?: string
  bindings?: { roleId: string; scope: Scope }[]
}
export interface RoleBinding { id: number; userId: string; username: string; scope: Scope; managed?: boolean }
export interface Role {
  id: string
  name: string
  builtin: boolean
  editable: boolean
  permissions: string[]
  bindings: RoleBinding[]
  /** whoever holds the role must log in with a second factor */
  requireTwoFactor: boolean
  /** the configuration file owns the role: name, permissions, two-factor switch and deletion are locked here */
  managed?: boolean
}
export interface CatalogueEntry { permission: string; global: boolean; group: string; requires: string }
export interface RolesAnswer { roles: Role[]; catalogue: CatalogueEntry[] }
export interface AccessCheck {
  permission: string
  global: boolean
  allowed: boolean
  reason?: string
  via: { bindingId: number; roleId: string; roleName: string; scope: Scope }[]
}
export interface AccessTargets {
  servers: { id: string; name: string; tags: string[] }[]
  tags: { tag: string; servers: number }[]
  users: { id: string; username: string; displayName: string; status: UserStatus }[]
}
export interface AuditEntry {
  id: number
  ts: string
  actorId: string
  actor: string
  serverId: string
  action: string
  target: string
  detail: string
}
export interface AuditQuery { actor?: string; server?: string; action?: string; from?: string; to?: string }
export interface InviteInfo { username: string; displayName: string; expiresAt: string }
export interface SetupInput { code: string; username: string; displayName?: string; password: string }

// ---- login providers (docs/api.md "Login providers") ----

export type ProviderKind = 'oidc' | 'discord'
export interface LoginProviders { local: boolean; providers: { id: string; kind: ProviderKind; name: string }[]; passkeys?: boolean }
export interface Provider {
  id: string
  kind: ProviderKind
  name: string
  enabled: boolean
  issuer?: string
  clientId: string
  /** the client secret is write-only: only this flag comes back */
  clientSecretSet: boolean
  scopes?: string[]
  groupClaim?: string
  allowedEmailDomains?: string[]
  guildId?: string
  users: number
  issuerLocked: boolean
  /** the exact redirect URI to register at this provider ("" without a public URL) */
  redirectUri: string
  /** the configuration file owns the provider */
  managed?: boolean
}
export interface ProvidersAnswer { publicUrl: string; callbackBase: string; localLogin: boolean; localLoginManaged?: boolean; providers: Provider[] }
export interface ProviderInput {
  id?: string
  kind?: ProviderKind
  name?: string
  enabled?: boolean
  issuer?: string
  clientId?: string
  clientSecret?: string
  scopes?: string[]
  groupClaim?: string
  allowedEmailDomains?: string[]
  guildId?: string
}
export interface TestLoginResult {
  providerId: string
  error?: string
  subject?: string
  name?: string
  email?: string
  groups: string[]
  linkedUser?: string
  bindings: { subject: string; roleId: string; roleName: string; scope: Scope }[]
  noAccess: boolean
}
export interface GroupBinding extends Binding { subject: string }
export interface KnownGroup { subject: string; providerId: string; holders: number }
/** a configured login provider as the group form needs it (enabled or not, no secrets) */
export interface BindingProvider { id: string; kind: ProviderKind; name: string; guildId?: string }
export interface GroupBindingsAnswer { bindings: GroupBinding[]; known: KnownGroup[]; providers: BindingProvider[] }

// ---- second factor, passkeys, sessions, API tokens (docs/api.md "Two-factor login, passkeys and API tokens") ----

/** What POST /auth/login answers when a second step is needed (no session yet). */
export interface LoginOutcome { twoFactor?: { methods: ('totp' | 'passkey' | 'recovery')[]; expiresIn: number } }
export interface PasskeyInfo { id: number; name: string; createdAt: string; lastUsedAt: string | null }
export interface Security {
  provider: string
  required: boolean
  breakGlass: boolean
  stage: 'full' | 'enrol'
  totp: boolean
  passkeys: PasskeyInfo[]
  passkeysAvailable: boolean
  passkeyLogin: boolean
  recoveryLeft: number
  fresh: boolean
  hasSecondFactor: boolean
  /** the account reached the cap of wrong authenticator or recovery codes: authenticator codes are refused until then */
  twoFactorLockedUntil: string | null
}
export interface TotpSetup { secret: string; uri: string; qr: string }
export interface SessionRow { id: string; method: string; stage: string; createdAt: string; expiresAt: string; current: boolean }
export interface TokenInfo {
  id: string
  name: string
  service: boolean
  ownerId: string
  owner: string
  createdBy: string
  createdAt: string
  expiresAt: string
  lastUsedAt: string | null
  revokedAt: string | null
  status: 'live' | 'expired' | 'revoked'
  bindings: Binding[]
}
export interface TokenInput { name: string; expiresInDays?: number; service?: boolean; bindings: { roleId: string; scope: Scope }[] }
export interface TokenOptions extends AccessTargets { roles: Role[] }

// ---- configuration file (docs/api.md "Configuration file") ----

/** One finding in a configuration file. `message` and `hint` are English text from the server and are shown as they are. */
export interface ConfigProblem { line: number; column: number; path?: string; code: string; message: string; hint?: string }
export interface ConfigPending { kind: 'user' | 'server'; name: string; line: number; column: number }
export interface ConfigChange { kind: string; action: string; name: string }
export interface ConfigStatus {
  source: 'flag' | 'ui' | 'none'
  path?: string
  readOnly: boolean
  /** the file in use was set in the UI and runs with the grants of the account that uploaded it */
  uploaded?: boolean
  hash?: string
  appliedAt: string | null
  checkedAt: string | null
  trigger?: string
  changes: number
  pending: ConfigPending[]
  warnings: ConfigProblem[]
  error: null | { at: string; trigger: string; problems: ConfigProblem[] }
}
export interface ConfigAnswer {
  status: ConfigStatus
  /** secrets are replaced; null when the file is not shown (see contentError) or there is none */
  content: string | null
  /** why the file is not shown: it does not parse (the YAML error with line and column) */
  contentError?: ConfigProblem | null
  retentionDays: number
  /** settings the file owns: `localLogin`, `identifierRetentionDays` */
  owned: string[]
  /** objects the file owns, per kind */
  managed: { roles: number; bindings: number; providers: number; serverTags: number }
  version?: number
}
export interface ConfigCheck { ok: boolean; problems: ConfigProblem[]; changes: ConfigChange[]; pending: ConfigPending[]; warnings: ConfigProblem[] }
export interface ConfigApplied { changes: ConfigChange[]; pending: ConfigPending[]; warnings: ConfigProblem[]; status: ConfigStatus }

// ---- chat moderation and removing a person's data (docs/api.md "Chat moderation", "Removing a person's data") ----

export type ChatVerdict = 'abuse' | 'spam' | 'neither' | 'unsure'
export type ChatReviewView = 'open' | 'other' | 'done'
export interface ChatMessage { name: string; team: string; text: string; seconds: number; target: boolean }
export interface ChatScore { score: number; threshold: number; flagged: boolean }
/** Only with a verdict AND an answer of the service; never before a person decided. */
export interface ChatResult { review: '' | 'flagged' | 'borderline' | 'sample'; language: string; abuse: ChatScore | null; spam: ChatScore | null; model: string }
export interface ChatReviewItem {
  id: string
  serverId: string
  ts: string
  channel: 'all' | 'team'
  messages: ChatMessage[]
  state: 'waiting' | 'ready' | 'scored' | 'failed'
  verdict: ChatVerdict | null
  verdictBy: string | null
  verdictAt: string | null
  verdictState: 'queued' | 'sent' | 'gone' | null
  result: ChatResult | null
}
export interface ChatReviewList { items: ChatReviewItem[]; total: number; open: number }

export type ChatServiceState = 'off' | 'not_ready' | 'connecting' | 'ok' | 'unavailable' | 'unauthorized' | 'wrong_address' | 'other_client' | 'key_unreadable'
export interface ChatModerationSettings {
  enabled: boolean
  url: string
  keySet: boolean
  state: ChatServiceState
  stateSince: string
  dropped: number
  /** messages refused since the start, because the player list of the server had not been read yet */
  skipped: number
  waiting: number
  open: number
  deletions: { pending: number; refused: { at: string; status: number; code: string }[] }
}
export interface ChatModerationInput { enabled: boolean; url: string; key?: string; /** the new address is another service than the one that holds messages (`409 service_in_use`) */ newService?: boolean }
export type ChatTestError = 'unauthorized' | 'wrong_address' | 'no_connection' | 'timeout' | 'rate_limited' | 'service_error' | 'unexpected_answer' | 'context_not_ready' | 'other_client'
export interface ChatTestResult { ok: boolean; contextReady: boolean; error?: ChatTestError }

export type EraseKind = 'uuid' | 'hwid' | 'steamId'
export type EraseStart = { sessionId: number } | { kind: EraseKind; value: string }
export interface EraseIdentity {
  kind: EraseKind
  value: string
  names: string[]
  visits: number
  servers: string[]
  firstSeen: string | null
  lastSeen: string | null
  links: { via: 'start' | EraseKind; value?: string }[]
  selected: boolean
  shared: boolean
  online: boolean
}
export interface EraseCounts { sessions: number; logLines: number; checks: number; bans: number; audit: number }
export interface ErasePreview { identities: EraseIdentity[]; online: boolean; counts: EraseCounts; token: string }
export interface EraseResult extends EraseCounts { deletions: number; ringLines: number }
