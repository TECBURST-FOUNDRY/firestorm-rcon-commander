# Firestorm RCON Commander HTTP API (v1)

Base path `/api`. JSON in and out, UTF-8. Times are RFC 3339 strings (UTC).
The UI under `/` is the embedded `web/dist`. This file is the contract between
`internal/api` and `web/src/api`; change both together.

## Conventions

- Auth: session cookie `panel_session` (a session belongs to one user).
  Every endpoint except `POST /api/auth/login` and `GET /api/health` needs
  it; without it: `401`. Every route also declares a permission and where its
  server scope comes from, see "Accounts, roles and permissions" below.
- The `Host` header must be one the panel is configured for (default: the
  listen host, `localhost`, `127.0.0.1`, `::1`; flag `-allowed-hosts`);
  otherwise `403 forbidden` for every request, UI included.
- Writes (`POST`, `PATCH`, `DELETE`) need header `X-Panel: 1` and, if the
  browser sends `Origin`, a same-origin one; otherwise `403`.
- Limits of the web server (`internal/api/limits.go`): request line and headers 16 KB (`431`); a request has 15 s to send
  its body (event streams have no body and no read time); a `GET` that announces a body is `400 bad_request`; a route
  without a session takes a body of 8 KB (`400 bad_request` above); 16 of them per client and 256 in all may be in
  the handler at once (`429 too_many_requests`); 1024 open connections in all and 256 per client address (an IPv6 client counts by its /64),
  a connection over a limit is closed unanswered; a trusted proxy (`-trusted-proxy`) counts in the total only, and
  behind it 256 requests per real client may be open (`429 too_many_requests`).
- A request whose account was disabled, or whose session ended, while its body was still arriving is `401 unauthorized`
  and is not carried out.
- Errors: HTTP 4xx/5xx with body
  `{"error": {"code": "<snake_case>", "params": {"k": "v"}}}`.
  The UI translates codes; the API never returns sentences meant for users.
  Codes in use: `unauthorized`, `forbidden`, `bad_request`, `not_found`,
  `invalid_password`, `too_many_attempts`, `too_many_requests`, `too_many_streams`, `rcon_not_connected`,
  `rcon_timeout`, `invalid_credentials`, `rcon_error` (params.message = raw game text),
  `invalid_player`, `invalid_map`, `missing_text`, `unknown_action`, `player_changed`, `server_busy`,
  `runtime_unavailable` (server has runtime `none`), `runtime_failed` (params.output),
  `server_name_taken`, `invalid_server`, `ban_not_found`, `no_identifier`,
  `conflict` (params.reason `credentials_changed`), `user_taken`, `user_disabled`, `role_name_taken`, `role_in_use`, `lockout`,
  `role_builtin`, `invite_invalid`, `invalid_setup_code`, `key_needed`, `deletions_pending`, `incomplete`, `check_not_found`, `managed_by_config`, `config_invalid`, `config_readonly`, `config_none`, `config_not_uploaded`, `internal`.
- HTTP status per code: `unauthorized` 401, `forbidden` 403, `bad_request`
  `invalid_player` `invalid_map` `missing_text` `unknown_action`
  `invalid_server` (params.field) `no_identifier` 400, `internal` 500 (503 when the database does not answer: nothing was decided or changed, try again; the UI keeps the session), `not_found` `ban_not_found` 404 (a ban
  for an unknown player: `invalid_player` 404), `server_name_taken`
  `runtime_unavailable` `player_changed` `server_busy` `conflict` (params.reason) 409, `too_many_attempts` `too_many_requests` `too_many_streams` 429, `rcon_error` 502,
  `rcon_not_connected` 503, `rcon_timeout` 504, `runtime_failed` 500. A wrong
  `current` password on `POST /api/auth/password` is `400 invalid_password`
  (not 401, so the UI does not treat it as a lost session).
- `bad_request` carries `params.field` where one field is at fault, e.g.
  `next` (new password shorter than 12 or longer than 72 bytes), `password`
  (see PATCH below), `updateCommand` (`update_when_empty` without an update
  command), `durationMinutes` (above 5256000 = ten years), `name` (a ban name of more than 100
  characters), `text` (an action text of more than 500 characters).
- `not_found` is also what a server answers when the account may not see it
  at all (no `servers.view`), so existence is not revealed.
- `no_identifier`: a ban has nobody to match (no hwid, steamId, uuid, ip), or a
  ban from a player row would have to fall back to the IP alone while
  `matchIp` is false.
- IDs: servers have a slug id (`[a-z0-9-]{1,40}`), chosen from the name on
  create and stable afterwards; the id of a deleted server is never given to
  another (bindings, bans, history and the log that still name it stay inert). Player IDs are the game's numeric IDs as
  strings.

## Types (TypeScript notation)

```ts
type ServerState = 'online' | 'connecting' | 'offline' | 'auth_failed'
type RuntimeKind = 'none' | 'systemd'   // 'docker' later
type ServiceState = 'active' | 'inactive' | 'failed' | 'activating' | 'unknown'
type Team = 'GDI' | 'Nod' | 'Spectator' | string

interface ServerSummary {
  id: string
  name: string            // display name in the panel
  serverName: string      // name the game reports (server list name)
  state: ServerState
  host: string
  rconPort: number
  gamePort: number | null
  map: string
  players: number
  maxPlayers: number
  bots: number
  build: number | null    // from the RCON banner
  versionName: string
  updateAvailable: boolean
  service: ServiceState
  runtime: RuntimeKind
  pending: PendingAction | null
  tags: string[]
}

interface PendingAction { kind: 'restart' | 'update'; when: 'empty'; since: string }

interface Player {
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
  ip: string        // sensitive; '' without players.view_identifiers
  hwid: string      // sensitive, '' if unknown or hidden
  steamId: string   // sensitive, '' if unknown or hidden
  uuid: string      // sensitive, '' if unknown or hidden
  keys?: IdKeys     // only without players.view_identifiers, see "Identifier keys"
  joinedAt: string | null
}

/** Opaque keys of a person's identifiers; a missing key = that identifier is unknown. */
interface IdKeys { ip?: string; hwid?: string; uuid?: string; steamId?: string }

interface ServerDetail extends ServerSummary {
  game: Record<string, string>   // GameInfo pairs as the game sends them
  info: Record<string, string>   // ServerInfo pairs
  rotation: string[]
  playerList: Player[]
  config: ServerConfig
}

interface ServerConfig {
  name: string
  host: string
  rconPort: number
  gamePort: number | null
  passwordSet: boolean          // read-only; the password is never returned
  runtime: RuntimeKind
  unit: string                  // systemd unit name, when runtime = systemd
  userUnit: boolean             // systemctl --user
  updateCommand: string         // optional; argv split on spaces, no shell;
                                // '' in answers without servers.update_command
  updateCommandSet: boolean     // read-only; true when there is one (also when hidden)
  autoUpdateWhenEmpty: boolean
  tags: string[]
  tagsManaged: boolean          // the config file owns the tags (read-only in the UI)
}

interface ServerInput extends Omit<ServerConfig, 'passwordSet'> {
  password?: string             // set or change; omit to keep
  passwordFile?: string         // alternative to password; only inside the
                                // operator's -password-dir (else 400 invalid_server
                                // field passwordFile), one line, at most 256 bytes
}
// password (and the content of a password file): at most 256 bytes, no control character
// (else 400 invalid_server, field password).

interface LogLine { seq: number; ts: string; kind: string; text: string; actor?: string; chatId?: string }
// actor: the user behind a 'panel' line (an action started from the UI)
// chatId: the id of the chat moderation check of a player's message; only while that is switched on and the message was taken in
// kind: 'chat' | 'player' | 'admin' | 'vote' | 'map' | 'game' | 'rcon' | 'panel' | 'other'

interface Ban {
  id: number
  name: string
  hwid: string; steamId: string; uuid: string; ip: string   // sensitive; '' unless players.view_identifiers holds on the whole reach and on every source server
  known?: { ip?: boolean; hwid?: boolean; uuid?: boolean; steamId?: boolean }
                                // instead of the values (never keys): which identifiers the ban holds
  matchIp: boolean
  reason: string
  reach: 'server' | 'tags' | 'all'
  serverId: string | null       // reach server: its id, else null
  tags: string[]                // reach tags
  createdBy: string             // user name; '' for bans from before accounts
  liftedBy: string
  canLift: boolean              // the caller has bans.lift on the whole reach
  hiddenTags?: number           // reach tags: how many tags are not named in `tags` because no server the caller may see carries them
  createdAt: string
  expiresAt: string | null      // null = permanent
  active: boolean               // false when expired or lifted
  liftedAt: string | null
  hits: number                  // how often it kicked someone
  lastHitAt: string | null
}

interface Session {             // player history entry
  id: number                    // names the session in POST /api/bans (sessionId)
  serverId: string
  playerId: string
  name: string
  team: string
  ip: string; hwid: string; uuid: string; steamId: string   // sensitive, '' without the permission
  keys?: IdKeys
  joinedAt: string
  leftAt: string | null
}

interface UpdateStatus {
  latest: { build: number; name: string; checkedAt: string } | null
  error: string | null
  servers: { id: string; build: number | null; outdated: boolean }[]
}
```

## Endpoints

### Health and auth
- `GET /api/health` -> `{ok: true, version: string, sourceUrl: string}` (no auth; `sourceUrl` is the `-source-url` setting, the UI links it as "Source code")
- `POST /api/auth/login` `{username, password}` -> `204` + cookie |
  `400 bad_request` `{field: username}` | `401 invalid_credentials` (unknown
  user, wrong password or disabled user: the same answer) |
  `429 too_many_attempts`. A username of more than 64 bytes (after trimming) is
  `400 bad_request` `{field: username}` before anything is counted or audited.
  Throttling never sleeps: an attempt that a limit refuses gets `429` at once
  and holds no connection, no goroutine and no password check. A client is
  the peer address, or the one behind a trusted proxy: an IPv4 address, or the
  /64 of an IPv6 address (IPv4-mapped IPv6 counts as IPv4). Limits, all within
  a 10 minute window:
  - per client: 10 failures, then `429` for everything from that client
    (spraying many usernames from one address);
  - per *(username, client)* pair: 5 failures lock that pair; strangers
    cannot lock the owner out from other addresses;
  - per username (all clients together): after 5 failures an attempt is only
    accepted after a "not before" time, 1 s after the last failure, doubling
    with every further failure up to 30 s. An earlier attempt gets `429` with
    `Retry-After` (seconds) and is not counted.
  A success sets a device cookie per account, `panel_device_<12 hex>` (the
  hash of the lower-case login name; HttpOnly, SameSite=Strict, Secure behind
  TLS, when a trusted proxy (`-trusted-proxy`) sends `X-Forwarded-Proto: https` (when it sends the header, the header decides, `http` included), or, without that header, when the request's `Host` is the host of an https `-public-url` (a LAN or loopback address of the same installation over plain http gets no `Secure` flag; the cookie names do not change, so sessions survive an update), path `/api/auth/`, one year), bound to the user and the current
  password. Logging in as another account in the same browser keeps it. The
  old shared name `panel_device` is still read and is replaced by the
  per-account cookie at the next login. A password change retires every device
  token, so `POST /api/auth/password` sets a fresh one for the caller's
  browser. A browser that sends it for that user is exempt from the client
  limit, the username gate and the pair lock, so a shared address (CGNAT, a
  proxy without `-trusted-proxy`) cannot lock the owner out; its failures
  count per device instead, 5 per 10 minutes, and its password check has its
  own bcrypt slots, so strangers queueing for the general ones cannot queue it
  out. The queue for a password check ends with the request.
  The client, pair and username counters are fixed-size tables of 65,536
  slots each (24 bytes a slot, 4.5 MiB in all), indexed by an HMAC of the key
  under a secret that is random per process. Nothing is ever evicted: keys
  that share a slot share its count, so a collision, or a flood of fresh
  names, can only make a limit stricter, never reset one. The price is that a
  flood of fresh names tightens the limits of innocent keys (and so of every
  browser without a device cookie) until its window ends; a browser with a
  device cookie is not affected. A right password takes back its own attempt
  and forgives no earlier failure. The device and password-change counters exist
  only after a successful authentication and live in a separate bounded map.
  **Break-glass:** the counters are in memory, so restarting the commander
  clears every login limit (a stranger holding the username gate of `admin`
  closed, a flood). Behind a reverse proxy set `-trusted-proxy`, else every
  visitor is one client: the panel logs a warning, at most once an hour, when a
  request from loopback carries `X-Forwarded-For` while none is set (nothing at
  start). `X-Forwarded-For` entries may carry a port (`1.2.3.4:5678`,
  `[::1]:443`). Audit rows are append-only (never edited): one `login.failed`
  row for the first failure of a *(username, client)* pair in 10 minutes (typed
  name in `target`, the client in `detail`, no actor) and nothing for the later
  ones; one `login.locked` row per limit a failure reaches (`detail`: client,
  `pair`, `client` or `device`, and the number of failures); nothing for
  refused attempts.
- `POST /api/auth/logout` -> `204`
- `GET /api/auth/me` -> `Me` (any logged-in user):
  ```ts
  interface Me {
    user: string; userId: string; displayName: string
    initialPassword: boolean            // admin only: the generated password is still in use (never true when the operator set it with -initial-admin-password-file)
    globalPermissions: string[]         // global-only permissions held through a scope-all binding
    allPermissions: string[]            // scopable permissions held on every server (a scope-all grant): what creating a server checks
    servers: Record<string, string[]>   // visible server id -> scopable permissions on it
    ban: {
      all: boolean; tags: { tag: string; servers: number }[]
      typed: { all: boolean; tags: string[] }
    }
    // ban.all: may ban on every server (a scope-all grant); ban.tags: the tags
    // whose servers (counted over the whole fleet) all lie in the ban scope.
    // ban.typed: where the account may also type identifier values into a ban
    // (it needs players.view_identifiers on the whole reach, see POST /api/bans);
    // for a single server `servers` says it.
    chatModeration: boolean             // the chat moderation has a page for this account, see "Chat moderation" below
  }
  ```
- `POST /api/auth/password` `{current, next}` -> `204`, or `200 {revokedTokens: n}` when n > 0 API tokens of the caller ended with the old password (the page says so before the button and tells the number after it) (an account with a second factor also needs a fresh check: `428`) (next 12 to 72 bytes, else `400 bad_request` `{field: next}`); changes the caller's own password and sets a fresh device cookie for the caller's browser (the old tokens are retired). The change is written only against the hash the current password was compared with: when a reset link, an administrator or another change got in between, it does nothing and answers like a wrong current password (`400 invalid_password`), and no session, token or device token changes.
  Wrong `current` passwords are limited like a login: 5 within 10 minutes lock the
  caller's password change (`429 too_many_attempts`).

## Accounts, roles and permissions

Every route declares a permission and where its server scope comes from: the
path id, the request body (ban reach, session), a filter on a list or stream,
or no server (global-only permission). A test walks all routes and fails on
a route without a declaration. The permission catalogue, the built-in roles
(Viewer, Moderator, Admin, Super admin) and the evaluation are in
`internal/rbac`; the permission of a route is below each endpoint.

- Without `servers.view` on a server every route for it answers `404
  not_found`; with it but without the route's permission `403 forbidden`.
- Lists and streams (`/api/servers`, `/api/events`, `/api/history`,
  `/api/bans`, `/api/updates`) contain only what the caller may see. A caller
  with the route's permission on no server at all gets `403`.
- Tag scopes are evaluated at every request with the server's current tags.
  When a user is disabled, their roles or bindings change, or a server's tags
  change (for users with a tag-scoped binding) their sessions end and their
  open streams close at once; the UI shows the login page.
- `servers.tags`, `servers.connection`, `servers.update_command`,
  `servers.create`, `servers.delete`, `users.manage`, `rbac.manage`,
  `auth.manage`, `settings.manage`, `players.erase` count only from a scope-all binding.
  `console.run` is effective only together with `players.view_identifiers`, and `chat.review` only together with `log.view`
  (`rbac.Requires`: one table; the evaluation, the access check, the roles and the `requires` of the role catalogue all read it).
  `chat.review` is in the built-in roles Moderator, Admin and Super admin and not in Viewer. The built-in roles are not stored:
  an update that adds a permission gives it to them at once, and custom roles never get it by themselves.
- Every write action, login, failed login, user, role and binding change and
  every opening of identifiers is written to the audit table (`GET /api/audit`).
  An *opening* is a request or stream connection that returns identifier
  values to a caller who has `players.view_identifiers`: `GET /api/servers/{id}`
  and the detail streams when a player has identifiers, history pages with
  rows, ban lists with identifier values, the raw log stream, `/api/events?server=`.
  One entry per request or connection, not per pushed event.

### Users, invites and first-run setup

`{id}` of the routes below is a user, role or binding id, never a server. All of
them are global-only: they need a scope-all binding.

| Route | Permission | Notes |
|---|---|---|
| `GET /api/users` | `users.manage` | every account: `{id, username, displayName, status (active, disabled, invited), provider, createdAt, lastLoginAt, bindings[], pendingInvite}`. A reader without `rbac.manage` gets each binding as role and scope kind only (`scope: {kind}`, `appliesTo` 0, no `unknown`): server ids and tags name servers it may not see |
| `POST /api/users` `{username, displayName?, bindings?[{roleId, scope}]}` | `users.manage`; bindings also `rbac.manage` | creates an account without a password and an invite: `201 {user, invite: {token, expiresAt}}`. The token is in this answer only. `409 user_taken` (case-insensitive). Username: ASCII letters, digits, `.`, `-`, `_`, 3 to 32 characters (`400 bad_request {field: username}`); display and role names may not contain control or Unicode format characters (zero-width, bidi). Accounts that exist keep their names. A failed creation is rolled back and logged (`user.create`, then `user.delete` with "rolled back") |
| `GET /api/users/{id}` | `users.manage` | one account |
| `PATCH /api/users/{id}` `{displayName?, disabled?}` | `users.manage` | the whole request is checked before any part is applied. Disabling ends the sessions and streams of the account and revokes the invites for it and the invites it made. `409 lockout` if it would leave no scope-all Super admin that can log in (enabled, with a password) |
| `DELETE /api/users/{id}` | `users.manage` | removes the account, its bindings, sessions and invites; `409 lockout` as above. Audit rows and ban records keep the name as text |
| `POST /api/users/{id}/invite` | `users.manage` | a new invite link: for an account without a password the first-password link, for one with a password a password reset (the password stays until the link is used; the old links stop working; accepting it ends the account's sessions and API tokens). `201 {token, expiresAt}`; `409 user_disabled`; `403 forbidden {reason: self}` for one's own account (people change their own password with the current one: `POST /api/auth/password`) |
| `DELETE /api/users/{id}/invite` | `users.manage` | revokes pending invites; `403 forbidden {reason: self}` for one's own account (the link the host made with `-reset-password` may be the only way back in) |
| `POST /api/users/{id}/bindings` `{roleId, scope}` | `rbac.manage` | `201` binding; the target user's sessions end. The caller needs the grant ceiling over the target user too (`403 grant`). A direct binding is checked against what the caller holds through its own direct bindings only: permissions that come from a group or a Discord role never authorise it, and granting `super_admin` needs the caller's own direct Super admin binding with scope all (`403 grant`). The same rule applies when a role that people hold directly is edited to grow. Scope `{kind: all}`, `{kind: servers, servers: [id]}` (ids must exist, `400 invalid_server {field: scope}`) or `{kind: tags, tags: [tag]}` (a tag no server carries is stored and shown as inert). Super admin only with `all` |
| `DELETE /api/bindings/{id}` | `rbac.manage` | `409 lockout` for the last active scope-all Super admin binding and for the caller's own last `rbac.manage`; the grant ceiling of making the binding applies to removing it (`403 grant`), and so does the rule for managing the account that loses access: the account itself for a `user:` binding, the owner for the binding of an API token (`403 grant` when it holds more than the caller may manage): a direct binding is removed only by direct authority, so rights that come from a group cannot strip an account and then manage it |

A binding in an answer: `{id, roleId, roleName, scope, appliesTo, unknown[], inert}`.
`appliesTo` counts the servers it covers now, `unknown` lists server ids that do
not exist and tags no server carries, `inert` is true for a scoped binding that
covers no server (a deleted server, an unused tag): it does nothing and the UI
offers to remove it.

**Grant ceiling.** Nobody grants what they do not hold: a binding with a
servers scope needs the role's permissions on each of those servers; one with a
tags scope needs them, per tag, through a grant that covers the tag itself
(scope all, or a tags scope containing that tag), because it covers every
server tagged so later: a servers grant that happens to cover today's servers
of the tag does not count. A role may only get or lose permissions the editor
holds on all servers, and an account may only be reset, disabled, deleted,
renamed, bound or stripped of a binding by someone who holds everything that
account's bindings grant (same rules). `403 forbidden {reason: grant}`. So an
account manager cannot take over a Super admin, nor make itself one.

**Invites.** A link is `<origin>/invite#<token>` (the token is in the fragment,
never sent to the server except in a request body). 32 random bytes, stored as
a SHA-256 hash, valid 7 days, single use, revoked by the next invite for the
same account. An invite carries its creator's authority, not more: it stores the
creator, and every lookup and accept (under the admin lock) requires that the
creator still exists, is enabled, holds `users.manage` and still holds
everything the invited account's bindings grant. Pending invites of an account
are revoked when its access grows (a binding is added, a role it holds gets
permissions, a server's tags change or a server with tags is added and it has tag scopes) or it is disabled,
except the link the command line made (`-reset-password`): it carries the host's authority, not a creator's, and is
the host's way back in, so growth does not revoke it, and all invites an account made are revoked when it is disabled or deleted or
loses `users.manage`. Public routes:

- `POST /api/invite/lookup` `{token}` -> `{username, displayName, expiresAt}`
- `POST /api/invite/accept` `{token, password}` -> `204` + session and device
  cookies (the invitee is logged in); `400 bad_request {field: password}`
  (12 to 72 bytes, as a password change). Other sessions of the account end. For
  the `admin` account it also clears the initial-password flag and file.

Every failure (unknown, malformed, used, expired, revoked, disabled or deleted
account) is the same `404 invite_invalid`, so nothing says whether a token or an
account exists; so is a link whose creator lost its authority. Failures count
per client (IPv4 or IPv6 /64): 20 in 10 minutes give `429 too_many_attempts`
before anything is checked. There is no counter over all clients (it would let
a few addresses lock everyone out of their links). The stored hash is compared
in constant time.

**First-run setup.** On an install without users and without
`-initial-admin-password-file` the commander writes a code (20 characters, in
groups of five) to `<data>/setup-code` (mode 600) and logs its path.

- `GET /api/setup` -> `{required: true}` (the setup is open while a setup code exists and the install has no user at all, at start and while running; an account of any kind closes it, so an install of an older version that has only provider accounts works as before). While it is open `GET /api/auth/start` and the callback answer `302 /login?error=setup_open` and make no account
- `POST /api/setup` `{code, username, displayName?, password}` -> `204` +
  session: creates the first account, bound to Super admin with scope all, and
  deletes the file. The username follows the rule of new accounts (ASCII letters,
  digits, `.`, `-`, `_`, 3 to 32 characters). `403 invalid_setup_code`; `400 bad_request {field}`;
  `429` after 10 wrong codes from a client in 10 minutes (no counter over all
  clients).

With any user present both routes answer `404 not_found` like an unknown path.
A restart before setup keeps the code; a code file next to an install that has
users is deleted at start.

### Two-factor login, passkeys, sessions and API tokens

**Login with a second step.** `POST /api/auth/login` answers `204` and the session cookie when the account has no
second factor and no role it holds requires one. With a second factor enrolled it answers
`200 {twoFactor: {methods: ("totp"|"passkey"|"recovery")[], expiresIn: 300}}` and sets the cookie `panel_2fa` (the
ticket: HttpOnly, SameSite=Strict, path `/api/auth/`, 5 minutes): **no session, no device cookie, no login time**. The
ticket lives in memory, is bound to this browser (cookie) and to the client address, and is spent by one successful second
step (five wrong answers also end it). A device cookie never skips the second step. A holder of a role that requires
two-factor login and has no factor gets `204` and an **enrolment-only session** (`stage: "enrol"`, at most one hour, no
device cookie): every route except those marked below answers `403 two_factor_required`, and its principal holds
nothing.
- `POST /api/auth/2fa` `{method: "totp"|"recovery", code}` (public, needs the ticket) -> `204` + cookies, or for a recovery
  code `200 {recoveryLeft}` | `401 invalid_code` | `401 two_factor_expired` | `429 too_many_attempts`.
  TOTP is RFC 6238 (HMAC-SHA1, 6 digits, 30 s) accepted for the previous, the current and the next step; a step newer than
  the last one used is required, so a code works once (and an older step never after a newer one). Recovery codes
  (`xxxx-xxxx-xxxx`, ten at a time) are stored as keyed hashes and work once. Both are spent with one atomic update.
  Attempts are throttled like passwords in the same fixed-size counters that never evict (per client, per (username,
  client) pair, per username with the doubling "not before" time), whether or not a device cookie is sent.
  **Per-account cap.** Those limits only pace guesses, so each account also counts its wrong TOTP and recovery-code
  answers whatever the client (login step and reauth together, an exact table keyed by user id, so accounts never share a count):
  **20 per 24 hours**, the window fixed from the first wrong answer. At the cap TOTP answers are refused until the window
  ends: `429 second_factor_locked {retryAfter}` (seconds, also the `Retry-After` header), the right code included.
  Recovery codes and passkeys stay usable (they cannot be guessed), and so do an admin reset and `-reset-two-factor`; a
  reset or a newly confirmed authenticator clears the count. Reaching the cap writes one audit row `user.2fa_locked`. The
  state is `twoFactorLockedUntil` (null or a time) on `GET /api/account/security` and on the user (admins).
- `POST /api/auth/2fa/passkey/begin` (public, needs the ticket) -> WebAuthn request options; `POST
  /api/auth/2fa/passkey/finish` with the browser's answer as the body -> `204` + cookies. The challenge is taken out of
  memory before it is checked: an answer can be used once. A sign counter that does not grow (when either value is
  nonzero) is refused.
- `POST /api/auth/passkey/begin`, `POST /api/auth/passkey/finish` (public): passwordless sign-in for a local account
  that switched on "passkey sign-in" (`PUT /api/account/passkey-login`). It follows the local-login switch and the
  break-glass rule (`CanLogIn`), refuses disabled accounts, and is counted per client. The ceremony id is the cookie
  `panel_passkey` (5 minutes). A client holds at most 20 open ceremonies (a new one replaces its own oldest); the table
  holds 4,096 in all, and when it is full of live ceremonies a client with none gets `429 too_many_attempts`, nobody's
  ceremony is evicted.
- `GET /api/auth/providers` has `passkeys: boolean` (a relying party exists).
- Passkeys: relying party ID and origin come from `-public-url` (https, or `http://localhost`; an IP address or no
  public URL gives `409 no_public_url`); user verification is required, attestation is `none`, every passkey is a
  discoverable credential, at most 10 per account.

**Account security** (session routes, never a token; a local account only, `409 provider_user` for provider accounts).
Routes marked (E) are open to an enrolment-only session.
- `GET /api/account/security` (E) -> `{provider, required, breakGlass, stage, totp, passkeys: [{id, name, createdAt,
  lastUsedAt}], passkeysAvailable, passkeyLogin, recoveryLeft, fresh, hasSecondFactor, twoFactorLockedUntil}`.
- **Fresh check.** Sensitive actions need a strong check in the last 5 minutes, from **every kind of account**: creating a
  token, every change that creates accounts or access (`POST /api/users`, `POST /api/users/{id}/invite`, `POST /api/users/{id}/bindings`,
  `POST /api/group-bindings`, `DELETE /api/users/{id}/two-factor`, `POST|PATCH|DELETE /api/roles`, `POST|PATCH|DELETE /api/providers`,
  `PUT /api/auth/local-login`, `PUT /api/config`, `POST /api/config/host-mode`, and enabling a disabled account (`PATCH /api/users/{id}` `{disabled: false}`; disabling needs no check); the admin pages ask through the re-login dialog and
  repeat the call, the form keeps its input (an account of a login provider reauthenticates at the provider: that leaves the page, so a form that is open is lost; the page it returns to is one of the pages of accounts and access); a database that does not answer while the `428` is made is `503 internal`; API tokens never reach these routes, they cannot hold `users.manage`, `rbac.manage` or `auth.manage`), ending another session (`DELETE /api/account/sessions[/{id}]`, not the current one), and for an account with a
  second factor a password change; plus, as an **explicit reauth** (the login itself does not count in a full session),
  adding or removing a factor or passkey, new recovery codes and the passkey sign-in switch. A login (password, second
  factor, passkey or provider) marks its session fresh for 5 minutes; a reauth marks it fresh and reauthed. An
  enrolment-only session, just authenticated by its password, may enrol its first factor without a reauth ("whoever
  enrols first owns the factor"; admins see pending enrolments as a required role with no factor). Otherwise `428
  reauth_required {method: "password"|"second"|"provider", provider?}`.
  `POST /api/account/reauth` (E) `{method: "password"|"totp"|"recovery", value}` -> `204` | `401 invalid_code` | `429`
  (the same counters) | `429 second_factor_locked` for `totp`; `POST /api/account/reauth/passkey/begin|finish` (E) for a
  passkey. **A provider account** (`method: "provider"`, with its provider id) logs in at its provider again:
  `GET /api/auth/start?provider=<id>&reauth=1&return=</tokens|/account/security|/password>` with the session cookie (a
  link, so the Strict cookie is sent) -> `302` to the provider (OIDC `prompt=login&max_age=0`; the ID token must carry `auth_time` at or after the start of the flow, 60 s skew allowed, else `?reauth=error`; Discord
  `prompt=consent`). The flow keeps the session's id, because the way back carries no session cookie. The callback marks
  that session fresh only when the identity is the account of the session, then `302 <return>?reauth=ok`; another
  identity, a failure or a vanished session is `302 <return>?reauth=error` and changes nothing (no session is made, no
  account is switched or created). `return` is one of the three local pages, else `/account/security`.
- `POST /api/account/totp` (E, fresh) -> `{secret, uri, qr}` (the QR code is a PNG `data:` URL made on the server, no
  external service; the secret is encrypted at rest with the key file `mfa-secret-key`, separate from the others);
  `POST /api/account/totp/confirm` (E) `{code}` -> `{recoveryCodes}` (shown once, only when it was the first factor);
  `DELETE /api/account/totp` (fresh).
- `POST /api/account/passkeys/begin` (E, fresh) `{name}` -> creation options; `POST /api/account/passkeys/finish` (E) with
  the browser's answer -> `201 {id, recoveryCodes?}`; `PATCH /api/account/passkeys/{id}` `{name}`;
  `DELETE /api/account/passkeys/{id}` (fresh); `PUT /api/account/passkey-login` `{enabled}` (fresh).
- The first factor ends the account's other sessions and turns an enrolment-only session into a full one with a **new
  session id** (new cookie). Removing the last factor of an account a role requires one for is `409 two_factor_required`;
  with no factor left the recovery codes go too. `POST /api/account/recovery-codes` (fresh) -> `{recoveryCodes}`.
- An account keeps at most 50 sessions per login stage (a full session, or one that only knows the password and still has to enrol or give a second factor): a login beyond that ends the oldest one of its stage, never the one just made, and logins that know only the password never end a full session.
- `GET /api/account/sessions` -> `[{id, method, stage, createdAt, expiresAt, current}]`; `DELETE
  /api/account/sessions/{id}`; `DELETE /api/account/sessions` (all others); ending any session but the current one needs
  a fresh check (`428`).
- `DELETE /api/users/{id}/two-factor` (`users.manage`): removes every factor and ends the account's sessions and API tokens. The grant
  ceiling applies (`403 grant`), never one's own account (`403 {reason: self}`). Audit `twofactor.reset`. Users have
  `twoFactor`, `twoFactorRequired` and `twoFactorLockedUntil`. Command line: `rcon-commander -data DIR -reset-two-factor
  NAME` (break-glass); it refuses a data directory without a database, a database without users and an unknown name, and
  never makes an admin. `-reset-two-factor` ends the API tokens too. Command line for a forgotten password: `rcon-commander -data DIR -reset-password NAME` prints a one-time link (`/invite#<token>`, 7 days, behind `-public-url` if given), never a password, stops the old password at once (it is replaced by a hash nobody knows, so the account still counts as one that can log in; an account that never had a password keeps its empty hash), turns passkey login off (a passkey stays as a second factor and no longer opens the account alone; if somebody else had access to the account, run `-reset-two-factor` as well) and ends the sessions and API tokens of the account, with their bindings; both reset commands write audit rows as "command line". Run it again when the link is lost; the link is the invite of the account, made by the host, so it needs no administrator's authority. It refuses a provider account, a disabled account and an account that could not use a password (local login off, not the break-glass admin), and a data directory without a database or without users.
- **Roles:** `requireTwoFactor` on `GET/POST/PATCH /api/roles`, also on built-in roles (only that field). Switching it off
  needs the grant ceiling over every binding of the role, in **both directions** (switching it on also ends sessions and
  stops the tokens of holders without a factor), and the actor must be able to manage (the rule of
  `POST /api/users/{id}/bindings`: the target may not hold more than the actor) every account that holds the role directly,
  the owners of tokens bound to it included (`403 grant`); on the Super admin role, any role that holds every Super admin
  permission, and any role a Super admin holds, only an actor with a direct all-scope Super admin binding may change it (`403`).
  `POST /api/roles` with `requireTwoFactor` checks the flag before anything is written and creates the role with it in one
  insert: a refusal (`403`) creates nothing, a created role always has its `role.create` audit row. The holders' sessions end. A local account holding such a role
  gets an enrolment-only session until it has a factor; a passkey counts. **Exempt:** accounts of login providers (their
  provider handles it) and the break-glass account **named `admin`** (two-factor optional; the UI strongly suggests it). The account of a first-run setup under another name is break-glass for password login only: it enrols a second factor like any other account. `GET /api/auth/me`
  has `stage`, `twoFactor`, `twoFactorRequired`, `breakGlass`, `token`.

**API tokens.** `Authorization: Bearer rct_...`. A request that carries an `Authorization: Bearer` header is judged by it
alone: a bad credential is `401` and **never falls back to the cookie**. Only the Bearer scheme is ours: another one
(HTTP Basic that a reverse proxy forwards) is ignored, the cookie decides and the `X-Panel`/`Origin` rule applies. A token request needs no `X-Panel` or
`Origin` (a browser cannot be made to send `Authorization` from another site); cookie requests keep the rule. Tokens are
the subject kind `token:<id>`: their own bindings (role + scope), the secret is shown once and only its SHA-256 is stored,
expiry default 90 days and at most 365 (`expiresInDays`), revocable, `lastUsedAt` written at most once a minute.
- A token **never** holds `users.manage`, `rbac.manage` or `auth.manage` (refused when binding: `409 token_role`, also for a
  role that contains one and for Super admin, and stripped at evaluation) and never gets a session route except
  `GET /api/auth/me` (`403 {reason: token}`).
- Its authority is its bindings **intersected with the owner's direct authority now** (a demoted owner's tokens shrink with
  them); a disabled or deleted owner's tokens are refused and revoked (they do not come back when the account is enabled).
  Open streams (`/api/events` and the others, SSE) end on revoke, expiry, and a change of the token's bindings or the
  owner's access.
- Creating: the ceiling and the direct-authority rule of `CheckBinding` judge every binding at creation. A user makes
  tokens for itself; `service: true` (a token with no owner) needs `rbac.manage`. Others' tokens: `auth.manage` lists and
  revokes any token, `rbac.manage` the service tokens. Every use is audited with the actor `token:<name> (<owner>|service)`
  (actor id `token:<id>`). A token is made only while the session of the request lives and the password hash of the
  account is the one the request began with, and it is kept only while it lives after its bindings are made: a
  session that ended while the request ran (a password change or reset from elsewhere) is `401 unauthorized`; a
  session that lives but whose password changed meanwhile (the same session changed it in another tab) is
  `409 conflict` with `params.reason: credentials_changed` ("try again"), and nothing is made. A token whose owner was
  reset between its making and its bindings gets no bindings and is `401`.
- `GET /api/tokens` -> the caller's tokens (plus service tokens for `rbac.manage`, all for `auth.manage`); `GET
  /api/tokens/options` -> `{roles, servers, tags, users: []}` for the token form (roles a token may hold and whose
  permissions the caller holds somewhere, the visible servers); `POST /api/tokens` `{name, expiresInDays?, service?,
  bindings: [{roleId, scope}]}` (fresh, every kind of account; a stale provider session gets `428` with `method: "provider"`)
  -> `201 {token, info}` (a server id that does not exist and one the caller may not see both answer `403 forbidden {reason: grant}`; a caller who sees every server gets `400 invalid_server`); `DELETE /api/tokens/{id}` -> `204` (`404` for a token the
  caller may not touch). Audit `token.create`, `token.revoke`.

New error codes: `invalid_code`, `two_factor_expired`, `two_factor_required`, `reauth_required`, `totp_active`,
`no_public_url`, `no_passkey`, `too_many_passkeys`, `invalid_passkey`, `passkey_exists`, `no_second_factor`,
`reauth_method`, `second_factor_locked`, `token_role`, `too_many_tokens`. New audit actions: `login.2fa_failed`, `user.2fa_locked`, `twofactor.enable|disable|reset|
recovery_used|recovery_regenerate`, `passkey.add|rename|remove|login_switch`, `session.revoke`, `token.create|revoke`,
`role.require_two_factor`.

An invite link that resets the password of an account with a second factor starts no session (`200 {loginRequired:
true}`): the person logs in with the new password and the second factor.

### Roles, access check and audit

| Route | Permission | Notes |
|---|---|---|
| `GET /api/roles` | `rbac.manage` | `{roles: [{id, name, builtin, editable, permissions[], bindings[{id, userId, username, scope}]}], catalogue: [{permission, global, group, requires}]}`. Templates first (Viewer, Moderator, Admin, Super admin), then custom roles by name. Groups: `players`, `chat_log`, `map_server`, `bans`, `history_audit`, `admin` |
| `POST /api/roles` `{name, permissions}` | `rbac.manage` | `201`. `409 role_name_taken` (case-insensitive, also against the templates); `400 bad_request {field: permissions, reason: dependency}` for `console.run` without `players.view_identifiers` and for `chat.review` without `log.view`; `403 forbidden {reason: grant}` for a permission the caller does not hold on all servers |
| `PATCH /api/roles/{id}` `{name?, permissions?}` | `rbac.manage` | `400 role_builtin` for a template (Super admin cannot be edited). Users bound to the role lose their sessions. Adding a permission needs it on all servers, and so does removing one (`403 grant`). A rename needs every permission of the role (`403 grant`) and, for a name the config file's bindings use (the old or the new one, unless the name is pinned to a role: the file's binding follows a role made in the UI by id from the first apply on, whatever it is called), the grant ceiling for each such binding, judged with the permissions the role will have after the change (`403 forbidden`, `reason: waiting_binding`); so does adding permissions to a role whose name the file uses. `POST /api/roles` with such a name needs the same ceiling |
| `DELETE /api/roles/{id}` | `rbac.manage` | `409 role_in_use {count}` while bound: `GET /api/roles` lists the bindings. Bindings of API tokens that no longer live (expired, revoked, gone) do not hold the role: they are removed first, with one audit row `binding.remove` per binding (target `token:<id>`) |
| `GET /api/access/check?user=&server=&permission=` | `rbac.manage` | `{user, server, checks: [{permission, global, allowed, reason?, via: [{bindingId, roleId, roleName, scope}]}]}`. Without `permission`: every permission (the matrix); `server` is needed for scopable ones. `reason` when denied: `no_grant`, `outside_scope`, `global_needs_all`, `needs_identifiers` (`console.run`), `needs_log_view` (`chat.review`), `unknown_server`, `disabled`. `404` for an unknown user or server |
| `GET /api/access/targets` | `rbac.manage` | `{servers: [{id, name, tags}], tags: [{tag, servers}], users: [{id, username, displayName, status}]}`: everything a scope or a check can name, for the binding dialog with its live preview and the check access pickers. The whole fleet, not only servers the caller may open |
| `GET /api/audit?actor=&server=&action=&from=&to=&limit=&offset=` | `audit.view` | newest first, `X-Total-Count`, `from`/`to` RFC 3339 (inclusive), `limit` 50 (max 200). Entries: `{id, ts, actorId, actor, serverId, action, target, detail}` |

Check access is decided with `rbac.manage` (it reveals roles and scopes);
`users.manage` alone gets `403`.

**Audit visibility.** A reader sees the rows of servers where it holds
`audit.view` *and* `servers.view`, also with `audit.view` on all servers: a
server the reader may not open has no rows, and the `server` filter and
`X-Total-Count` follow. Rows without a server (logins, user and role changes)
and rows of deleted servers need `audit.view` on all servers (a scope-all
binding). A `server` filter never widens that. In `target` and
`detail`, identifier values (IP, HWID, UUID, SteamID: console commands, for
one) are replaced by tags like `[ip]` unless the reader holds
`players.view_identifiers` on the row's server (rows without a server: on all
servers). That includes the client address in login rows. A reader who gets
values from a row writes one `identifiers.open` entry (surface `audit`) per
server and request.

Audit actions written by phase 2, always with the acting user: `user.create`,
`user.update`, `user.disable`, `user.enable`, `user.delete`, `invite.create`,
`invite.revoke`, `invite.accept` (actor: the invitee), `role.create`,
`role.update`, `role.delete`, `binding.add`, `binding.remove`,
`setup.complete`. Invite tokens and the setup code are never written.

Chat moderation writes `chat_moderation.update`, `chat_moderation.resend`, `chat_moderation.discard` and `chat.review` (see
"Chat moderation"); none of them holds a message, a player name or the key.

New error codes: `user_taken` 409, `user_disabled` 409, `role_name_taken` 409,
`role_in_use` 409, `lockout` 409, `role_builtin` 400, `invite_invalid` 404,
`invalid_setup_code` 403.

### Login providers and group bindings

Setup guides: `docs/login-providers/`. Provider routes need `auth.manage` (global-only), group bindings `rbac.manage`. A client secret is write-only: it is accepted on create and update and never returned or logged; `clientSecretSet` says there is one. Secrets and refresh tokens are encrypted at rest (AES-256-GCM, key file `provider-secret-key` in the data dir, mode 600).

Public (no session; the callback is in the route allow-list; Go's mux matches the pattern `GET /api/auth/callback/{provider}`, the server never reads the path itself):

- `GET /api/auth/providers` -> `{local: bool, providers: [{id, kind: "oidc"|"discord", name}]}`: what the login page shows. `local` is false while password login is off. Providers appear only when enabled and the public URL is set.
- `GET /api/auth/start?provider=<id>[&reauth=1&return=<page>]` -> `302` to the provider (a plain link; `reauth=1` is the provider login again of a signed-in account, see "Fresh check"). Sets the cookie `panel_oauth` (random flow id; HttpOnly, SameSite=Lax, 10 minutes; over https it is `__Host-panel_oauth` with `Path=/`, so a sibling subdomain cannot plant one). At most 20 pending logins per client: a client that starts more only loses its own oldest ones. Behind a reverse proxy without `-trusted-proxy` every visitor is one client, so the 20 are shared by everyone and one person can push out the pending logins of the others (they end in `state`); the existing `X-Forwarded-For` warning covers this, set `-trusted-proxy`. State, nonce and the PKCE (S256) verifier stay on the server. Failures redirect to `/login?error=<code>`.
- `GET /api/auth/callback/{provider}?code=&state=[&iss=]` -> `302 /` with the session cookie, or `302 /login?error=<code>`. The flow is consumed before the code is exchanged (a replay finds nothing), and a flow of another provider than the path names is refused as `state` (IdP mix-up: a provider that redirects the browser to another one cannot make the commander redeem that code at itself). When the provider's discovery document says `authorization_response_iss_parameter_supported`, `iss` must be present and the configured issuer (RFC 9207), else `token`; an `iss` that is present is compared whether or not discovery advertised it (section 2.4). A provider session without a refresh token lasts 8 hours, else 7 days. Codes: `state` (unknown, expired, replayed or foreign flow, state mismatch), `exchange`, `token` (issuer, audience, expiry, signature or nonce wrong), `provider` (unreachable), `not_in_guild`, `domain`, `no_public_url`, `disabled`, `denied`, `throttled` (60 starts, 10 new accounts per 10 minutes and client), `capacity` (200 accounts waiting), `account_disabled`. The redirect URI of a provider is `<public-url>/api/auth/callback/<provider id>` (`discord` for Discord), one per provider; the old shared `/api/auth/callback` is gone.

Admin:

- `GET /api/providers` -> `{publicUrl, callbackBase, localLogin, providers: [Provider]}`; `callbackBase` is `<public-url>/api/auth/callback/` (add the id being typed to show the URI before the provider exists); `Provider` = `{id, kind, name, enabled, issuer?, clientId, clientSecretSet, scopes?, groupClaim?, allowedEmailDomains?, guildId?, users, issuerLocked, redirectUri}` (`redirectUri` is the exact URI to register at it).
- `POST /api/providers` `{kind, id? (oidc), name, clientId, clientSecret, issuer | guildId, scopes?, groupClaim?, allowedEmailDomains?}` -> `201 Provider`, disabled. Discord has the fixed id `discord` and exists once; the id `discord` is reserved for it (an OIDC provider with that id is `400`), and Discord can be set up again after it was deleted (its subjects carry the guild, not the provider id). Setting it up again needs the grant ceiling for the bindings that still name it. Ids are never reused (`409 provider_id_taken`), names are unique (`409 provider_name_taken`), the issuer is https (http only on loopback) (`400`).
- `PATCH /api/providers/{id}` any of the create fields plus `enabled`. Enabling needs the public URL (`409 public_url_required`) and, because the group bindings of the provider apply again, the same grant ceiling as an identity change (`403 forbidden`, `reason: grant`). The issuer cannot change while accounts are linked (`409 issuer_locked`), and a changed issuer needs a new `clientSecret` in the same request (`400 bad_request`, `field: clientSecret`): the stored secret belongs to the old issuer and is never sent to a new one. A config file set through the UI that moves a provider to another issuer while keeping the stored secret is refused the same way (`422`, problem `issuer_secret`); a file on disk is the host's own decision. Disabling ends the sessions of its accounts; refused with `409 lockout` when no other Super admin who can log in would remain. **Identity settings** (issuer, client id, client secret, scopes, group claim, allowed e-mail domains, guild; a value equal to the stored one is no change) decide who a person is at the provider and which groups it holds, so one gate covers them: the actor must be able to grant every group binding of that provider (the grant ceiling; else `403 forbidden` with `reason: grant`), and while the provider is enabled the lockout rule is run as if its accounts could not log in (`409 lockout` when a Super admin would depend on it; add a second Super admin first, then rotate a secret or change the guild). A rename needs neither, and neither does disabling. A provider that is not usable (disabled, deleted, public URL unset) takes its accounts' sessions with it: every request of such a session is `401`, and a login that was in flight while it was disabled makes no session.
- `DELETE /api/providers/{id}` -> `204`; same lockout rule; the caller must be allowed to manage every linked account (the rule of disabling an account: no account that holds more than the caller; else `403 forbidden {reason: grant}`). A configuration upload that leaves a provider out deletes it and follows the same rule (problem `forbidden_grant`); the host's own `-config` file has no such limit; linked accounts stay for the audit trail but are **disabled** (`user.disable` rows, their sessions end), so a provider set up again under the same id (Discord) does not bring back the direct bindings of the old accounts. An administrator enables each account again on purpose (`PATCH /api/users/{id}` `{disabled: false}`).
- `POST /api/providers/{id}/test` -> `{url}`: start a test login (also for a disabled provider); the UI sends the browser to `url`. The callback redirects to `/providers?test=<id>`; no account, session or group is stored.
- `GET /api/providers/test-result` -> `{providerId, error?, subject, name, email, groups: [subject], linkedUser?, bindings: [{subject, roleId, roleName, scope}], noAccess}`: the result for the admin who ran it, once (10 minutes). `404` when there is none.
- `PUT /api/auth/local-login` `{enabled: bool}` -> `{localLogin}`: password login for everyone but the break-glass `admin`. The exemption belongs to the original `admin` account by user id (the name `admin` cannot be made again by anyone once it is deleted); on an install made through the first-run setup it is the account of the setup, whatever its name (an install set up earlier under another name than `admin` has no break-glass account). Switching off ends the other local sessions and invite links stop working; `409 lockout` when no Super admin could log in afterwards.
- `GET /api/group-bindings` (`rbac.manage`) -> `{bindings: [Binding & {subject}], known: [{subject, providerId, holders}], providers: [{id, kind, name, guildId?}]}`; `known` are the groups of people logged in now (the picker). `providers` are all configured login providers, enabled or not, for the binding form: no secrets, no client id, `guildId` only for Discord. A Discord role is bound by its numeric id only; the form never sends a role name, and the server refuses one.
- `POST /api/group-bindings` `{subject, roleId, scope}` -> `201`. Subjects: `group:<provider id>:<group>` (provider must exist) and `discord:<guild id>:<role id>` (guild must be the configured one; the guild id as role id is every member); anything else, and Super admin, is `400`. The grant ceiling applies; for a group binding it counts everything the actor holds, groups included. A role that holds every permission of Super admin cannot be bound to a group (`409 group_super_admin`), and a role bound to a group cannot be edited up to that set (the same code): whoever controls a group at the provider could otherwise make itself a permanent direct Super admin. Remove with `DELETE /api/bindings/{id}`. Adding or removing a binding, or editing its role, ends the sessions and streams of everyone who holds the group now.

Changed: `GET /api/auth/me` has `provider` (`"local"` or a provider id) and `waiting` (a provider account without any grant: "No access yet"). Users have `status: "waiting"` and, for `rbac.manage` readers, `groups`. `POST /api/users/{id}/invite` and `POST /api/auth/password` answer `409 provider_user` for provider accounts. Audit actions: `provider.create|update|delete|test`, `provider.login`, `provider.revoked` (a refresh ended or changed someone's groups), `login.local_switch`, `login.failed` with the provider as target, `user.delete` (also for a waiting account that had no access for 30 days: it is removed). "Waiting" means an enabled account of a usable provider that never held a grant (`users.ever_granted`, set when a binding first applies at login or refresh, or a direct binding is added); disabled accounts, accounts of a paused provider and people whose groups only lapsed are never removed or counted.

### Configuration file

Format and rules: `docs/config.md`. Every route here needs `auth.manage` (global-only). A file is read from disk (`-config` / `PANEL_CONFIG`) or set here; it is never fetched from a URL.

- `GET /api/config` -> `{status, content, contentError, retentionDays, owned, managed, version}`. `status` = `{source: "flag"|"ui"|"none", path?, readOnly, hash?, appliedAt, checkedAt, trigger?, changes, pending: [{kind: "user"|"server", name, line, column}], warnings: [Problem], error: null | {at, trigger, problems: [Problem]}}`. `uploaded` is true when the stored file runs with the grants of its uploader (see `POST /api/config/host-mode`). `readOnly` is true when the file comes from `-config` (the UI shows it, `path` is only given then). `error` is the last file that was refused: the last good configuration keeps running. `content` is the text of the file in use (`null` when there is none), with every client secret value replaced by `<redacted>` (found on the YAML node tree, so flow mappings, one-line JSON, quoted and block scalars, multi-line values, escaped or explicit keys and anchors or aliases of a secret are all covered; the lines stay the same; a value that is exactly an `${ENV}` reference stays). A file that does not parse (or that holds a secret that cannot be hidden safely) is not shown: `content` is `null` and `contentError` is the Problem (`{line, column, code, message}`) of the YAML error; otherwise `contentError` is `null`. `owned` lists the settings the file owns (`localLogin`, `identifierRetentionDays`); `managed` counts the objects it owns (`roles`, `bindings`, `providers`, `serverTags`). Every Problem: `{line, column, path?, code, message, hint?}`; **`message` and `hint` are English text, an exception to "codes, not sentences"**: the file is written by the host, who reads them verbatim with `file:line:column` (the CLI and the log print the same), the UI localises only its own chrome.
- `POST /api/config/validate` `{content}` -> `200 {ok, problems, changes: [{kind, action, name}], pending, warnings}`: the whole check against the live state (users, ownership, grant ceiling of the caller, lockout) with nothing written.
- `PUT /api/config` `{content}` -> `200 {changes, pending, warnings, status}`: validates, applies in one transaction and stores the text as `<data>/config.yaml` (mode 600). `422 config_invalid {problems}` and nothing happens when anything is wrong; `409 config_readonly` when `-config` is set. The uploader's own grants bound the file: a role, binding, tag or provider change that the caller could not make in the UI is a `forbidden_grant` problem; changing roles or bindings needs `rbac.manage` too, tags `servers.tags`; a provider reads only `<data>/secrets/<its id>.secret` (`secret_file_provider`; a secret another provider holds is `secret_shared`) and `${ENV}` references are refused (`secret_env_upload`); `settings.publicUrl` is refused (`public_url_upload`); bindings and `serverTags` may name only users and servers that exist (`unknown_user`, `unknown_server`: "create the user first"). The upload stores its uploader: every later apply of the stored file runs with that account's current grants, and a file whose uploader is gone, disabled or without `auth.manage` is refused with `status.error` (`uploader_gone`, `uploader_disabled`, `uploader_no_access`) while the last good state stays; upload it again to take it over. The per-change audit rows carry the uploader's id.
- `POST /api/config/reload` -> `200 {status}` (`409 config_none` without a file): reads the file again (a file on disk acts with host authority, a stored upload as its uploader). A bad file answers `200` with `status.error` set.
- `POST /api/config/host-mode` -> `200 {status}`: Super admin only (a direct all-scope Super admin, else `403`). Switches the file stored in the data directory from the authority of its uploader to host authority (clears the uploader), writes the audit row `config.host_mode` and reloads it. `409 config_not_uploaded` when the file is not an upload (no file, `-config`, or already host mode). A hand edit of `<data>/config.yaml` stays judged as the uploader's until then.
- `GET /api/config/export` -> the UI-owned roles, bindings, providers and server tags as YAML in the file format (`Content-Disposition: attachment`), every entry with `adopt: true`, secrets as `clientSecretFile: secrets/<id>.secret` placeholders. It names users, servers and tags, so it is for `auth.manage` holders, who already see the roles and providers.
- `PUT /api/config/retention` `{days}` -> `{retentionDays}`: how long IP, HWID, UUID and SteamID stay in player history, and how long the moderation log is kept (0 = forever, at most 3650). `400 bad_request {field: days}`; `409 managed_by_config` while the file owns the setting.

**Ownership.** `GET /api/roles`, `GET /api/providers` and the bindings carry `managed: bool`; `GET /api/servers` has `tagsManaged`; `GET /api/providers` has `localLoginManaged`. Editing or deleting an object the file owns, changing the tags of such a server, the local-login switch or the retention while the file owns them is `409 managed_by_config {object: role|binding|provider|tags|setting}`. Objects made in the UI stay editable; a file entry that names a UI-owned object is a `role_conflict`, `provider_conflict`, `binding_conflict` or `tags_conflict` problem unless it says `adopt: true`.

**Audit.** One row per applied change with actor `config file` (`role.create|update|delete`, `binding.add|remove`, `provider.create|update|delete`, `server.update` for tags, `login.local_switch`, `config.retention`, `config.apply` for ownership of a setting). Global rows carry the role name and the scope kind, never server or tag names. The person who uploads, reloads or exports writes `config.store`, `config.reload`, `config.export`, `config.rejected`, `config.host_mode`. The daily retention job writes `identifiers.purge` (actor `retention job`) with the number of history rows that lost their identifiers plus the moderation log rows it deleted.

**Names the file waits for.** `POST /api/users` (and the acceptance of an invite) and `POST /api/servers`, or a rename through `PATCH /api/servers/{id}`, onto a name the file in use keeps entries for answer `403 forbidden {reason: waiting_binding|waiting_tags, binding}` when the caller could not grant those entries (grant ceiling, direct authority, Super admin only from a direct Super admin, `servers.tags`); `binding` names the entry. `DELETE /api/users/{id}` is `409 managed_by_config {object: binding}` while the user holds a binding the file owns. A role the file's name is pinned to that gets new permissions is judged like a rename onto the name: every binding of the file that resolves to the role (pinned or not) must be grantable by the caller with the resulting permissions (a rename without new permissions stays exempt). A role that leaves the file removes the bindings of API tokens to it (audit `binding.remove`) and revokes a token left with none (`token.revoke`); the answer's `warnings` name the tokens (`token_bindings_removed`). Every server name the file uses is held: `serverTags` entries, and `servers` scopes of bindings (for a create the caller must hold the role everywhere, for a rename over the renamed server), whether the name is free, pinned to another server or retired; only a name pinned to the very server that is renamed back onto it passes unchecked. The audit row of a refusal names `servers.tags` for `waiting_tags` and `rbac.manage` for `waiting_binding`. A server renamed after the file named it keeps its entries (`warnings`: `server_renamed`), and so does a role made in the UI that a binding's role name was pinned to (`role_renamed`); a server that was deleted leaves a tombstone: the entries apply to no server, `warnings`: `server_deleted`, and a server that takes the name later does not inherit them. A reload that has to read a file that changed meanwhile answers `status.error` with `file_changed`; when the services cannot re-read a committed change `status.error` is `reload_failed` until they could.

New error codes: `managed_by_config` 409, `config_invalid` 422, `config_readonly` 409, `config_none` 409, `config_not_uploaded` 409.

### Identifier keys

Without `players.view_identifiers` (on the server of a player or history row;
on every server of a ban's reach *and* every server its values came from) the
API never sends `ip`, `hwid`, `uuid`, `steamId`: the fields are `""` and, for
players and history rows, `keys` holds an opaque key per known identifier
instead (`k_` + 16 hex digits, a keyed hash of kind and value; the key is in
`<data>/identifier-key`, mode 600). The same value has the same key
everywhere, so aliases can be grouped and "HWID known" shown, but a key cannot
be turned into a value or guessed.

- **Ban rows never carry keys**, for anyone: `known` says which identifiers a
  ban holds and the values come only with the permission. A key on a ban made
  from typed values would confirm a guess (create, list, compare keys); a key
  on a ban made from a value of another server would confirm that value
  there.
- **Keys only go to principals without the permission.** A principal who
  reads raw values on some servers and keys on others could otherwise compare
  the two and learn the raw value of a player on a server where it lacks the
  permission. Where it holds the permission everywhere it needs no keys.
- Raw log lines (`/log`, `line` events) and the `output` and game error text
  of actions have values replaced by key-less tags such as `[ip]` (a key
  computed from text a caller can write would let them confirm guesses). Ban
  `name` and `reason` get the same treatment for callers who may not see the
  ban's identifiers; `q` matches that redacted text.
- `q` of the history search matches names only without the permission; `q` of
  the ban search matches the redacted name and reason, plus the identifier
  values of rows the caller may read.
- A ban stores the **source servers** of its identifier values: the server of
  the history session or live player, and for every alias the servers of the
  history where its values were found. Typed values have none. A ban from
  before sources were stored (migrated) has unknown sources and needs the
  permission on all servers.

### Fleet
- `GET /api/servers` -> `ServerSummary[]` (sorted by name; `servers.view`, only visible servers)
- `POST /api/servers` `ServerInput` -> `201 ServerSummary` (`servers.create`;
  `tags` also need `servers.tags`, `updateCommand` `servers.update_command`,
  `passwordFile` and a `runtime` other than `none` `servers.connection`,
  `autoUpdateWhenEmpty` `server.update` on all servers). Server ids are never
  reused: a server added later under the name of a deleted one gets a new id
  (`eu-one-2`), so it inherits none of the old one's bindings, bans or history.
- `GET /api/servers/{id}` -> `ServerDetail` (`servers.view`; identifiers as keys without `players.view_identifiers`)
- `PATCH /api/servers/{id}` `Partial<ServerInput>` -> `ServerSummary`. Needs
  `servers.view` plus, for every field that is *present* in the body, **whatever
  its value** (a field sent unchanged needs the same permission: an answer that
  depended on the value would let a caller guess the update command or a
  password file): `host`, `rconPort`, `password`, `passwordFile`, `runtime`,
  `unit`, `userUnit` -> `servers.connection`; `updateCommand` ->
  `servers.update_command`; `tags` -> `servers.tags` (these three global-only);
  `autoUpdateWhenEmpty` -> `server.update` on that server (it runs the update
  command); `name`, `gamePort` (and an empty body) -> `server.settings` on that
  server. Clients must send only the fields they change and the account may
  change. Tags are a set: stored sorted and without duplicates, so reordering
  them changes nothing and ends no session. A name that collides with a
  server the caller may not see is refused with the same `400 invalid_server`
  `{field: name}` as any other bad name; with a visible server it is `409
  server_name_taken`.
  - **Password files.** `passwordFile` may name any file inside `-password-dir`, for any server. The panel remembers no address
    for a file, so whoever may change a server's connection (`servers.connection`) can point it at a file of another server
    and use that password: grant `servers.connection` only to people who may use every password in that folder.
  - Changing `host` or `rconPort` needs `password` (or `passwordFile`) in the
    same request, else `400 bad_request` `{field: "password"}`: the stored
    password is never sent to a new address. The UI should ask for it.
- `DELETE /api/servers/{id}` -> `204` (`servers.delete`; stops managing it; does not touch the game)
- `GET /api/events[?server=<id>&since=<seq>&epoch=<epoch>]` -> SSE, the one stream a
  browser tab opens (HTTP/1.1 allows 6 connections per host). Events:
  - `event: servers` `data: ServerSummary[]` — full list once on connect (visible servers only)
  - `event: server` `data: ServerSummary` — whenever one changes
  - `event: removed` `data: {id}`
  - `removed` and `server` events reach only subscribers who may see that server
  - with `server=<id>` (404 `not_found` if unknown or not visible) also, for that server:
    - `event: epoch` `data: {epoch}` — first, once on connect, only with `log.view`. It names the run of the
      instance the line numbers (`seq`) belong to; a replaced instance (its connection settings changed) or a
      restarted panel numbers from 1 again under a new epoch. A client that held another epoch clears its lines and
      starts over. Send the epoch you hold as `epoch=`: with another one the server ignores `since` and `Last-Event-ID`
      and sends the log from the start
    - `event: detail` `data: ServerDetail` — once on connect, then on every change
    - `event: line` `data: LogLine` with `id: <seq>` — only with `log.view`; the ring (seq > `since`)
      first, then live lines; resume as for `/log` below (`Last-Event-ID`
      wins over `since` when larger)
    - when that server is removed the detail/line events stop; `removed` arrives and the stream stays open (a
      reconnect would only get 404)
    - when the server's instance is replaced (host, port, password or runtime changed) the stream ends at once; the
      client connects again and gets the new instance's `epoch`, `detail` and log
  - comment pings every 20 s; every write has 10 s, a reader that stops reading loses its stream
  - an account (or token) may hold 32 streams of any kind and the panel 512 in all; more is `429 too_many_streams`
  - the UI closes its stream while the page has been hidden for 2 s and opens it again, with a fresh list, when the page is shown
  - A stream ends at once when its session is revoked (logout, password change
    from another session) or expires; this holds for every stream below too.

### One server
The two streams below still work; the UI uses only `/api/events?server=`.
- `GET /api/servers/{id}/stream` -> SSE (`servers.view`), `event: detail` `data: ServerDetail`;
  once on connect, then whenever anything in it changes (players, game,
  config, state). Comment pings every 20 s. Replaces polling `GET /api/servers/{id}`.
- `GET /api/servers/{id}/log?since=<seq>` -> SSE (`log.view`; identifiers in lines become tags without `players.view_identifiers`), `event: line` `data: LogLine`;
  sends the ring (last 500), then live lines (`?epoch=` as for `/api/events`; this stream sends no `epoch` event, the UI uses `/api/events`). Every event has `id: <seq>`;
  on an automatic reconnect the browser sends `Last-Event-ID`, which the
  server treats as `since` (the larger of the two wins).
- `POST /api/servers/{id}/actions` `{action, playerId?, text?, playerName?, playerJoinedAt?, announce?}` -> `{output: string}`
  (needs `servers.view` and per action: `kick`/`forcekick`/`revokeadmin` `players.kick`;
  `makeadmin` `console.run` (an admin in the game may run every RCON command there);
  `mute`/`unmute` `players.mute`; `kill`/`team`/`spectate`/`unspectate`
  `players.manage`; `warn`/`message`/`adminmessage` `players.message`;
  `say`/`announce` `chat.send`; `changemap`/`endmap`/`swapteams` `map.manage`;
  the user's name goes to the log line and the moderation log)
  - player actions (need `playerId`): `kick`, `forcekick`, `mute`, `unmute`,
    `kill`, `team`, `spectate`, `unspectate`, `makeadmin`, `revokeadmin`, `warn` (needs `text`),
    `message` (private message as Host, needs `text`), `adminmessage` (private
    admin message, `PAMsg`, needs `text`)
  - server actions: `announce` (admin message to everyone, `AMsg`, needs
    `text`), `say` (message as Host, needs `text`), `changemap` (`text` = map),
    `endmap`, `swapteams`
  - `kick`/`forcekick` use `text` as reason if given
  - `makeadmin` makes the player an admin of the game until they leave (`MakeAdmin`; the game does not save it). It needs
    `playerName`, unlike the other actions (else `400 bad_request` `{field: playerName}`). The game
    has no command that takes the rights away, so `revokeadmin` force-kicks the player, who may join again without them.
    Someone on the game's own list of admins (`AdministratorSteamIDs`) gets them again.
  - `text` is at most 500 characters (else `400 bad_request` `{field: text}`).
  - in `text` the characters `|`, `;`, `\`, `"` and the backtick reach the game as `/`, `,`, `/`, `'` and `'`: a
    console may read them as the end of a command.
  - `announce: true` with `kick`, `forcekick` or `mute` (else `400 bad_request` `{field: announce}`): see Announcements.
  - `playerName` and `playerJoinedAt` (RFC 3339) are what the moderator's dialog showed of the player. The game hands a player
    number to somebody else after a leave, so with either of them the server checks that the number still belongs to that
    player (the player list and the log's enter and leave lines; the name without regard to case, the join time within one second).
    A number that nobody holds or that belongs to someone else is `409 player_changed` and nothing is sent to the game. The UI
    always sends them. **An API client that sends only `playerId` keeps working** and gets no check: it acts on whoever holds the
    number at that moment.
- `POST /api/servers/{id}/console` `{command}` -> `{output: string}` (raw RCON; `console.run`, effective only with `players.view_identifiers`)
- `GET /api/servers/{id}/commands` -> `{commands: string[]}` (`console.run`, as the next two)
- `GET /api/servers/{id}/commands?help=1` -> `{commands: {name, help, syntax}[]}`:
  every command with the game's `Help <cmd>` text split at `Syntax:` into
  `help` (description) and `syntax` (both may be empty). Fetched at most four
  at a time, cached per RCON connection (cleared on reconnect); a command
  whose help failed has empty texts and is retried by the next call.
- `GET /api/servers/{id}/commands/{cmd}` -> `{help: string}`
- `POST /api/servers/{id}/runtime` `{action: 'start'|'stop'|'restart'|'restart_when_empty'|'update_when_empty'|'cancel_pending'}` -> `ServerSummary`
  (`server.runtime`; `update_when_empty` and cancelling a pending update need `server.update`). `start`, `stop` and `restart`
  are `409 server_busy` while a queued restart or update runs; the summary's `service` is `updating` during an update.
- `GET /api/servers/{id}/history?q=&limit=&offset=` -> `Session[]` (`history.view`; newest
  first, ties by id; `limit` default 50, max 200; `offset` default 0). The
  header `X-Total-Count` is the number of all matches, whatever limit and
  offset; an offset past the end gives `[]` and the total.

- `GET /api/history?q=&limit=&offset=` -> `Session[]`: the same search across
  all servers with `history.view` (`serverId` tells which), same paging and
  substring match on name, ip, hwid, uuid, steamId (`%` and `_` are literal);
  without `players.view_identifiers` on a row's server only the name matches.

### Bans
A ban has a **reach**: `server` (one id), `tags` (every server that carries one
of the tags *now*; tag bans are live) or `all`. Join and poll enforcement
applies a ban to a server when its reach covers it with the server's current
tags. Creating needs `players.ban` on every server in the reach at that moment
(`all`: a scope-all grant) else `403 forbidden` `{reason: "reach"}`. Every tag
is judged by itself: it must cover at least one server now and all of its
servers need the permission, so a tag that is empty today cannot widen the
ban later. An unknown server id or a tag nobody carries answers like one
outside the scope, `403 reach` (a scoped account must not learn which names
exist); only an account that holds the permission on all servers gets the `400
invalid_server` that names the typo. Lifting needs `bans.lift` on the whole
reach; a part of the reach that covers no server now (a deleted server, an
empty tag) counts like all servers.

- `GET /api/bans?q=&active=true|false|all&serverId=&limit=&offset=` -> `Ban[]`
  (`bans.view`; only bans whose reach covers a server with `bans.view` and `servers.view`; newest
  first; paged and counted like the history above; `serverId=*` lists only
  the bans with reach `all`, `serverId=<id>` those with reach `server` on it).
  `canLift` says whether the caller may lift each ban. Values or `known` as
  described under "Identifier keys"; `q` matches name and reason (redacted for
  callers who may not read the ban's identifiers) and the identifier values of
  rows whose reach and sources the caller may read them on.
- `POST /api/bans` -> `201 Ban`
  `{reason, durationMinutes?, reach?, serverId?, tags?, name?, matchIp?, announce?,` and either
  the values `hwid?, steamId?, uuid?, ip?` or `sessionId, identifiers?, aliasKeys?, aliasSessions?}`.
  - `reach`: `server` (with `serverId`), `tags` (with `tags`), `all`; absent:
    `server` if `serverId` is given, else `all`. Unknown reach or missing
    `serverId`/`tags`: `400 bad_request` `{field: reach}`; unknown or
    out-of-scope servers and tags: see above (`403 reach`).
  - With values: **the values need `players.view_identifiers` on the whole
    reach**, else `403 forbidden` `{reason: "identifiers"}` (a typed value
    would turn the ban list into a way to test guesses against the keys of
    players); everyone else bans by `sessionId` or from a live player. At
    least one of hwid, steamId, uuid, ip, else `400 no_identifier`; a ban with
    only an `ip` always matches on the IP. The values count as typed: the ban
    has no source servers.
  - With `sessionId` (a history `Session.id`): the server reads the identifiers
    from that session, so the caller never needs to see them. The session's
    server needs `history.view` and `servers.view` (else `404 invalid_player`, as for an unknown
    id); that server becomes the ban's source. `identifiers` (`"hwid" | "steamId" | "uuid" | "ip"`) picks which kinds
    to store (as for the player ban below; `ip` implies `matchIp`).
    `aliasKeys` (at most 20, else `400 bad_request` `{field: aliasKeys}`) is a list of `{hwid?, steamId?, uuid?}` with *keys* of other
    identifiers of the same person (the UI groups sessions by key); each
    entry becomes one more ban with the same reach and reason, with the
    values resolved on the server from the history the caller may see (only
    kinds listed in `identifiers`, if sent). An unknown key is `400 bad_request`
    `{field: aliasKeys}`; `aliasKeys` without `sessionId` too.
    `aliasSessions` is a list of other history session ids of the same person
    (together with `aliasKeys` at most 20): each one is resolved like
    `sessionId` (`history.view` and `servers.view` on its server, else `404
    invalid_player`; that server is a source of its ban), narrowed by
    `identifiers` (an alias is never matched on its IP), and becomes one more
    ban with the same reach and reason. Sessions that add nothing new are
    skipped. The history dialogs of the UI always ban by `sessionId` (and
    `aliasSessions`), also for accounts that see the values: typed values have no source, so a ban made from
    a history row with typed values and a tag reach would show the values of a
    server the readers may not see. Typed values belong to the create form of the Bans view.
  - `durationMinutes` <= 5256000; `name` at most 100 characters (else `400 bad_request` `{field: name}`); the ban records its creator.
- `POST /api/servers/{id}/players/{playerId}/ban` `{reason, durationMinutes?, reach?, tags?, allServers?, matchIp?, identifiers?, playerName?, playerJoinedAt?, announce?}` -> `201 Ban`
  (`players.ban` on the server and on the whole reach; the path server is the ban's source; `reach` defaults to
  `server` (this server), `allServers: true` means `all`, `reach: "tags"`
  needs `tags`;
  `identifiers` is a list of `"hwid" | "steamId" | "uuid" | "ip"`: when sent,
  only those known identifiers are stored and matched on, `ip` implies
  `matchIp` and `matchIp` is ignored; an unknown name is `400 bad_request`
  `{field: identifiers}`, a set with no known value `400 no_identifier`;
  when absent the behaviour below applies)
  (takes identifiers from the live player and from that player's open history
  session if it is the same name and was seen from the same address, then kicks).
  `playerName` and `playerJoinedAt` work as for the actions: a mismatch, or a player who has left, is `409 player_changed` and
  nothing is banned (a player who left is banned by `sessionId` at `POST /api/bans`). **A ban lasts, so a browser session must
  send `playerName` or `playerJoinedAt`**: without both it is `400 bad_request` `{field: playerName}` (after the `404
  invalid_player` for a number nobody holds). An API token may send the number alone, as for the actions. If neither hwid, steamId nor
  uuid is known and `matchIp` is false: `400 no_identifier`; the UI offers
  "ban the IP" (resend with `matchIp: true`) and warns that it hits everyone
  behind that address.
- **Announcements:** `announce: true` in a ban (both routes above), a kick or a mute tells the players about it with one
  admin message (`AMsg`), once per request, on every server where the caller has `servers.view` and `chat.send`, not only
  where the action applies. Servers that are not connected or have no players are left out. Without `chat.send` anywhere the
  action is done and nothing is announced. The line is English: `X received a 7 day ban for Cheating`, `X was kicked for AFK`,
  `X was muted by an admin` (no reason given). For a mute `text` is the reason. The game is English, so the UI sends
  its suggested reasons in English, whatever language it shows them in; a typed reason stays as typed. Name and reason keep only letters, digits, spaces and
  `_-.,:!?()[]'+*=~#@/`, 40 and 100 characters. Never announced: a player marked as a bot, a
  player who is not on the server (kick, mute) or is muted already, a ban without a name, a kick because of an existing
  ban. One audit row (`player.action`, target `announce`) holds the line and the number of servers it was handed to; each
  server's log shows the command and an error, if there was one.
- `DELETE /api/bans/{id}` -> `204` (`bans.lift` on the whole reach, else `403`;
  a ban the caller cannot see is `404 ban_not_found`; lifts the ban, keeps it in the list as inactive, records who lifted it)

### Removing a person's data
Two routes, global-only permission `players.erase` (only Super admin holds it by default; an API token never does). They remove one
person from the history, the moderation log, the audit log, the bans and the chat moderation, at the program and at the
chat moderation service. What is removed and what is not: [player-data.md](player-data.md).

Both take the same **start**: a history row (`sessionId`) or one typed value (`kind`: `uuid`, `hwid` or `steamId`, and `value`),
never both. A SteamID may be typed as decimal SteamID64, `0x0110...`, `STEAM_0:1:n` or `[U:1:n]`; it is turned into the
form the game writes before anything is searched.

- `POST /api/players/erase/preview` `{sessionId | kind, value, picks?: [{kind, value}]}` -> `200`
  ```json
  {
    "identities": [
      {"kind": "uuid", "value": "uuid-1", "names": ["Anna"], "visits": 2, "servers": ["s1", "s2"],
       "firstSeen": "2026-12-01T12:00:00Z", "lastSeen": "2026-12-01T17:00:00Z",
       "links": [{"via": "start"}, {"via": "steamId", "value": "0x0110000100000010"}],
       "selected": true, "shared": false, "online": false}
    ],
    "online": false,
    "counts": {"sessions": 2, "logLines": 9, "checks": 3, "bans": 1, "audit": 1},
    "token": "9f2c..."
  }
  ```
  `identities` are every UUID, hardware id and SteamID that shares a session with the start (the start itself first). `links`
  says what ties one to the start: `via` is `start`, or the kind (`uuid`, `hwid`, `steamId`) of the value both share.
  **A name or an IP address never links anybody.** `selected`: the identity is in the selection the `counts` are for. Without
  `picks` that is every identity linked through a UUID or a SteamID; an identity linked through a hardware id is never
  selected (a player can send any text as hardware id), and the hardware id of the start only when the row has no UUID or
  SteamID, or when it was typed. A hardware id that is picked takes only sessions that hold no UUID or SteamID that is not
  picked too (see the removal below). `picks` asks for the counts of another selection (each must be one of `identities`).
  `shared`: so many sessions hold this identifier (more than 100) that its other holders are not followed; `visits` is the
  count. `online`: a session of it is open. `counts`: `sessions` rows of the history, `logLines` of the moderation log, `checks`
  of the chat moderation (also those where the person is only context), `bans` that go with the selection by the rule below
  (bans are removed only when asked), `audit` rows in which a name is replaced. `token` is a hash of what `identities`
  shows. A typed value that no session holds is still one identity with `visits` 0 (the chat moderation service may hold
  messages under it).
  Errors: `400 bad_request {field: sessionId | kind | value | picks}`, `404 not_found` (no such history row), `409 too_many`
  (more than 20 000 sessions), `403`. A preview writes an `identifiers.open` audit row (surface `players.erase`) like any
  other opening of identifiers.
- `POST /api/players/erase` `{sessionId | kind, value, picks: [{kind, value}], bans: bool, token}` -> `200`
  ```json
  {"sessions": 2, "logLines": 9, "checks": 3, "bans": 0, "audit": 1, "deletions": 2, "ringLines": 9}
  ```
  Needs a fresh login (`428 reauth_required`, see Accounts). `picks` are exactly the identities to remove, each one of the
  preview's `identities` (`400 bad_request {field: picks}` otherwise, and when nothing is picked; a history row that holds
  no identifier at all is removed alone with empty `picks`); `token` is the preview's (it covers the identities, their sessions
  and the bans that hold any of them). **A session or ban goes when it holds a picked UUID or SteamID. A picked hardware id alone
  takes it only if it holds no UUID or SteamID that is not picked as well**: somebody who merely shares a hardware id stays
  unless his own UUID or SteamID is picked too. `bans: true` also deletes the bans that go by this rule (the person can join
  again, and the bans stop holding at once); without it they stay. `deletions` is the number of deletions queued for
  the chat moderation service (0 when none was ever set up), `ringLines` the lines dropped from the live logs.
  Errors: `409 changed` (the data differs from what the token covers: preview again), `409 player_online` (a session that
  would be removed is open, or a server holds the person right now, whatever the history has), `409 too_many`, `400 bad_request`, `404 not_found`, `428`, `403`, `503 internal` (the events the servers reported are not all written yet, `Retry-After` says when to try again; the database did
  not answer, or the transaction failed: every row is as it was, and the chat moderation is as before), `503 outcome_unknown`
  (the answer of the commit was lost and nothing shows whether it went through: preview again; the sessions are gone if it did).
  The audit row `player.erase` is written in the same transaction and holds counts only (`sessions=2 logLines=9 checks=3 bans=0
  audit=1 deletions=2`), no name and no identifier. The moderation log lines and audit rows that are removed or changed are only
  those that name the player by the structured reference (the player number and the name, on that server, within the time of
  an erased session, and not when the next session of the same number could claim them as well); see player-data.md.

### Chat moderation
The optional chat moderation sends chat messages to a scoring service the operator runs and shows people the messages the service
wants looked at (what it is, what leaves the program: [chat-moderation.md](chat-moderation.md)). A score never punishes anybody.
The settings are global and need `settings.manage` (a scope-all binding; a person at a session, never an API token: a token
holding it gets `403 forbidden` with `params.reason` `token` on every write below). Looking at messages and deciding needs
`chat.review` on the server (scopable, group `chat_log`, needs `log.view`; Moderator, Admin and Super admin hold it).

Without the feature (no service built in) every route below answers `404 not_found`, and `chatModeration` of `GET /api/auth/me`
is `false`.

**`GET /api/auth/me`, field `chatModeration`:** `true` when the account holds `settings.manage`, or `chat.review` on a server it
sees, **and** the page is there: the chat moderation is switched on, or flagged messages nobody decided on wait (on a server
the account may review; for `settings.manage`: on any server). A verdict still goes out when it is switched off, so the page
stays while such messages exist. `false` for everybody else.

| Route | Permission |
|---|---|
| `GET /api/chat-moderation` | `settings.manage` |
| `PUT /api/chat-moderation` | `settings.manage`, a fresh login, whatever the request changes |
| `POST /api/chat-moderation/test` | `settings.manage`, a fresh login when a key is typed or the address differs from the stored one |
| `POST /api/chat-moderation/resend` | `settings.manage` |
| `POST /api/chat-moderation/discard` | `settings.manage` |
| `GET /api/chat-reviews` | `chat.review` (filtered: only servers with `chat.review` and `servers.view`) |
| `PUT /api/servers/{id}/chat-reviews/{check}` | `chat.review` on the server (path scope) |

**Settings.** `GET /api/chat-moderation` and a successful `PUT` answer `200`:
```json
{
  "enabled": true,
  "url": "https://moderation.example.org:8443/api",
  "keySet": true,
  "state": "ok",
  "stateSince": "2026-12-23T21:40:02Z",
  "dropped": 0,
  "skipped": 0,
  "waiting": 0,
  "open": 3,
  "deletions": { "pending": 0, "refused": [ { "at": "2026-12-23T21:41:00Z", "status": 422, "code": "bad_request" } ] }
}
```
- `state`: `off`, `not_ready` (switched on, address or key missing), `connecting` (nothing has worked since the start or the last
  save; it stays so while there is nothing to send, use the test route), `ok`, `unavailable` (the service does not answer
  or is busy; sending goes on by itself), `unauthorized` (the key was refused), `wrong_address` (what answers is not the
  service), `other_client` (the service answers under another name than before, see below), `key_unreadable` (the sealed
  key no longer opens: the key file of the data folder was replaced; save a new key). `stateSince` is when it began.
- `dropped`: messages lost since the start because a queue was full. `skipped`: messages refused since the start because the
  list of the players of their server had not been read yet (their names are not known, so nothing is taken in; it ends by
  itself after the first poll of that server). `waiting`: checks not sent yet. `open`: flagged messages
  nobody decided on, on all servers. `deletions.pending`: deletions at the service still to go out; `refused`: deletions the
  service refused for good (status and its error code, never its text); they stay until the person is removed another way.
- **The key is never returned**, logged or audited: `keySet` says there is one.

`PUT /api/chat-moderation` `{enabled: boolean, url: string, key?: string, newService?: boolean}`. `enabled` and `url` are required (`url` `""`: none).
`key` absent: the stored key stays; `""`: remove it; else the new key (printable ASCII, no space, at most 512 bytes). The address is
`https`, or `http` to this computer only (the name `localhost` itself, not a subdomain of it, `127.0.0.1`, `::1`); no user name, query or fragment, at most 2048 bytes;
a trailing slash goes. The stored key is only ever sent to the stored address, and no redirect is followed. The checks run in this
order and the first that fails answers:
1. `400 bad_request` `{field: enabled | url | key}`.
2. `428 reauth_required`: every save needs a fresh login, also one that only changes the switch.
3. `409 incomplete`: switched on without an address or without a key (the key counts when one is stored or comes with the request).
4. `409 key_needed`: an address is given and its origin (scheme, host, port) is not the stored one (or none was stored), and no
   key comes with the request: a stored key never goes to another host.
5. `409 deletions_pending`: the address or the key would be cleared, the origin would change, or a service of another name would be
   confirmed, while deletions at the service are outstanding (they would "succeed" at a service that never knew the person).
   The origin compared is the one of the last service a check was sent to, also when the address was cleared since.
6. `409 service_in_use`: the origin would change (or the address and key were cleared and come back as another origin) while the
   service holds something: a message that was sent and answered, or a verdict that went out. Send `newService: true` to say that
   the new address is another service: what was sent stays at the old one, and verdicts and deletions reach only the new one.
   The name the new service gives is then asked for and compared before anything is sent.

Saving while `state` is `other_client` confirms the other service as the new one (same rules; the audit row says
`confirmed=other_client`).
- Switching off drops every check that was not sent yet; verdicts and deletions already queued still go out.
Audit: `chat_moderation.update`, `detail` lists what changed: `enabled=true host=moderation.example.org:8443 key=set|replaced|removed`
(`no change` when nothing did; `confirmed=other_client` when it confirmed another service); never the key, the path or the rest of the address.

`POST /api/chat-moderation/test` `{url?: string, key?: string}` (send `{}` to test the stored settings) -> `200`
`{"ok": boolean, "contextReady": boolean, "error"?: string}`. It asks the service for its status and stores nothing. The stored key
goes to the stored address only; to test another address a key must be typed (`409 key_needed` otherwise); `409 incomplete`
when address or key are missing; `400 bad_request` `{field: url | key}`. A problem of the service is `200` with `ok: false` and
`error` one of: `unauthorized` (key refused), `wrong_address` (not the service, a redirect or 404), `no_connection`,
`timeout` (20 seconds), `rate_limited`, `service_error` (5xx), `unexpected_answer`. Never the text of the service. Two codes come
with `ok: true`: `context_not_ready` (it works, but cannot score the context of a conversation yet) and `other_client` (it answers
under another name than the checks were sent under). Not audited.

`POST /api/chat-moderation/resend` `{since: RFC 3339}` or `{refused: true}` (exactly one) -> `{"count": n}`: with `since` the deletions that went through at or after it go out
again (the service was restored from a backup; use the time of the backup); with `refused` the deletions the service refused go out again (they were wrong once, for example a service that was updated since). `400 bad_request` `{field: since}` when both or neither is given. Audit
`chat_moderation.resend`, `detail` `count=2 since=2026-12-20T00:00:00Z` (`count=1 refused=true` for refused ones).

`POST /api/chat-moderation/discard` -> `{"count": n}`: every check nobody decided on is removed (flagged ones too), and deleted at
the service where it may hold them; decided ones stay. Audit `chat_moderation.discard`, `detail` `count=n`.

**The review list.** `GET /api/chat-reviews?view=open|other|done&server=&limit=&offset=` -> `200`, header `X-Total-Count`:
```json
{
  "items": [ ChatReviewItem ],
  "total": 12,
  "open": 3
}
```
`view`: `open` (flagged, no verdict; the default), `other` (the rest without a verdict), `done` (a verdict exists); newest first.
`limit` 1 to 200 (default 50), `offset` 0 or more; anything else, an unknown `view`, is `400 bad_request` `{field: view | limit | offset}`.
`server` limits the list to one server: `404 not_found` when the account does not see it, `403 forbidden` when it may not review there.
Only checks the service has answered are listed. `total` counts the view, `open` the flagged messages nobody decided on on the
servers the account may review (for the badge). `403` when the account may review no server. A list is `[]`, never `null`.
```ts
interface ChatReviewItem {
  id: string                 // the id of the check (a UUID)
  serverId: string
  ts: string                 // when the marked message was written
  channel: 'all' | 'team'
  messages: { name: string; team: string; text: string; seconds: number; target: boolean }[]
  // the marked message (target) and, as they were around it, up to three before (seconds < 0) and two after (seconds > 0), in order.
  // Names and texts as the log shows them; addresses, hardware ids, UUIDs and SteamIDs are already cut out of the texts.
  state: 'waiting' | 'ready' | 'scored' | 'failed'   // waiting: more messages may follow; ready: not sent or no answer yet; failed: the service never answered
  verdict: 'abuse' | 'spam' | 'neither' | 'unsure' | null
  verdictBy: string | null   // the account that decided (the name of the user, or of the token and its owner)
  verdictAt: string | null
  verdictState: 'queued' | 'sent' | 'gone' | null    // queued: not at the service yet; gone: the service no longer has the check
  result: ChatResult | null
}
interface ChatResult {      // only with a verdict AND an answer of the service; null otherwise
  review: '' | 'flagged' | 'borderline' | 'sample'   // why the service wanted a person to look
  language: string
  abuse: { score: number; threshold: number; flagged: boolean } | null
  spam:  { score: number; threshold: number; flagged: boolean } | null   // null when the service did not rate spam
  model: string
}
```
**No score, reason, language or model leaves the server before a person decided**: not in a list, not in a header or a count. The
views themselves (`open` is the flagged ones) are all a list says.

`PUT /api/servers/{id}/chat-reviews/{check}` `{verdict: "abuse" | "spam" | "neither" | "unsure"}` -> `200` `ChatReviewItem`, now
with its `verdict` and, when the service has answered, its `result` (`result` is `null` while it has not: `state` says why). A
verdict on a check that is still waiting or being sent is accepted and goes out once the service has answered; changing a
verdict works (the last one goes out); a verdict on a check that was given up (`failed`) puts it in the queue again. Errors:
`400 bad_request` `{field: verdict}`; `404 not_found` (no such server, or not visible); `403 forbidden` (no `chat.review` there);
`404 check_not_found` (no such check on that server, an id that is not the form of a check id, or it is gone: the UI says the
message was not taken in or has been removed); `409 off` (the check failed and the service is switched off: a verdict on it would never go out, switch it on first). Audit `chat.review`: `serverId` the server, `target` the id of the check, `detail` the verdict; never the text or a name.

Codes added by these routes: `key_needed`, `deletions_pending`, `incomplete` (all `409`), `check_not_found` (`404`).
The audit actions are `chat_moderation.update`, `chat_moderation.resend`, `chat_moderation.discard` and `chat.review`.

### Updates
- `GET /api/updates` -> `UpdateStatus` (`server.update` on at least one server; `servers` lists only visible servers)
- `POST /api/updates/check` -> `UpdateStatus` (same permission; fetches the manifest now)
