# Firestorm RCON Commander — design

The Firestorm RCON Commander is a web panel for running many Firestorm (Totem Arts, UE3/UDK) dedicated
servers from one place: live players, moderation, chat, console, bans, game
updates and service control. It ships as one program.

## Goals

- One view over a fleet of 120+ servers: health, map, players, version at a
  glance; drill into one server for moderation.
- Add, edit and remove servers from the UI.
- Fast moderation: kick, ban, mute from the player row, one or two taps.
- Bans that can be lifted: a ban list with search, temporary bans, unban.
- Update check: know when the game has a new build and which servers lag.
- Phone first: every screen works one-handed on a 375 px phone and scales up
  to a wide desktop.
- 14 UI languages: English (the source), German, French, Italian, Spanish,
  Brazilian Portuguese, Russian, Polish, Turkish, Japanese, Korean, Simplified
  Chinese, Hindi, Arabic (from right to left). Only English is in the initial
  bundle; the other locales load on demand.
- Privacy mode: one eye toggle masks IPs, HWIDs, UUIDs and SteamIDs
  everywhere, including free-text log lines, for screen sharing and streams.
- Open-source quality: clear packages, tests, docs, a release build that is a
  single binary with the UI embedded.

## Non-goals (for now)

- Controlling game servers on other machines. Everything the commander does
  with a game server goes through RCON, which reaches any server over the
  network. Starting, stopping and updating a server is offered only where the
  commander can do it locally (systemd on the same host; Docker later). A
  helper program installed on every game-server machine is not planned.
- Installing or patching the game itself. The panel detects updates and runs a
  per-server update command the operator configures (the Wine/launcher copy and
  the Docker image update differently).
- Exposing the panel to the internet. It listens on 127.0.0.1 by default;
  remote access goes through a VPN or reverse proxy the operator sets up.

## Anti-goals

- Losing control of a server because the panel's host is down: the panel is
  an extra, never in the path of the game.
- Silent bans that cannot be undone.
- Leaking player IPs or hardware IDs on a stream.

## Facts this rests on

- RCON: TCP line protocol, one line per message, fields separated by STX
  (0x02). Banner `v<proto>\x02<build>\x02<version name>`; auth `a<password>`
  -> `a<connId>`; subscribe `s`; command `c<cmd>` -> rows `r...` ended by `c`;
  log lines `l...`; errors `e...`. One command in flight per connection.
- What a game server may send is limited, because it is not trusted: a line is at most 64 KB and one command's answer at
  most 4 MB (beyond that the connection is dropped and the next try waits 5 minutes, not one second); a second `a` line on a
  connection is ignored; a log line is cut to 4096 bytes where it is read, and the ring and moderation log keep 2048 bytes of
  it and take at most 200 lines and 16 KB per second per server (player events, mutes and bans still see every line). Map starts run
  one pass at a time. The moderation log is written without IP, HWID, UUID and SteamID.
- Player list: `ClientVarList ID Name Team Ping Score Kills Deaths KDR Credits IP Admin`
  (first row is the header). Player refs in commands are `pid<ID>`.
- Bots: `ServerInfo` tells their number. They are not expected in `ClientVarList`: in the public source of Renegade X,
  whose RCON Firestorm seems to use, it lists people only, bots have a list of their own (`BotVarList`) and a `b` before
  their number (`GDI,b260,Name`). A row with such a number is skipped, so a server with only bots counts as empty. Not
  confirmed on a Firestorm server with bots yet.
- The server has no unban, ban list or mute state over RCON (`Help` lists
  kick, kickban, fkick, mineban, mineunban, textmute, textunmute, ...).
  `KickBan` writes into the game's own config in a format not yet observed.
- `ServerInfo` makes the game log a "Failed to load 'Transient'" warning on
  every call: cache it (>= 30 s).
- Log events the panel relies on:
  `PLAYER | Enter; | <team>,<id>,<name> | from | <ip> | hwid | <hwid> | ...`,
  `PLAYER | HWID; | player | <team>,<id>,<name> | hwid | <hwid> | <x> | <uuid> | ...`,
  `PLAYER | Exit; | <team>,<id>,<name>`, `PLAYER | ChangeName; ...`,
  `CHAT | ...`, `MAP | Start; | <map>`,
  `RCON | Command; | <conn> | executed: | <cmd>`.
- Version manifest: `MasterVersionURL` in `DefaultRenegadeX.ini`
  (`https://version.totemarts.services/launcher_data/version/<id>.json`);
  `game.version_number` (e.g. 18775) and `game.version_name`
  ("Release 1.0.1250"). Servers report their build in the RCON banner.
- Servers can run anywhere: the panel reaches each one over its RCON port
  (host:port + password). RCON is password-protected but plaintext TCP, so
  operators should allow the RCON port only from the panel's address.
- Service control (start/stop/restart, update command) needs local access to
  the server's host. It is optional per server (runtime `none` = RCON only).
  Today's home server is a systemd user service (Wine + Xvfb) on the panel's
  host. A Docker image for the server is planned; a docker runtime driver
  follows when it exists.

## Architecture

One Go binary, `rcon-commander`, with the Vue UI embedded.

```
cmd/rcon-commander            entry point, flags, wiring
internal/rcon         protocol client: dial, auth, subscribe, exec, keepalive,
                      reconnect with backoff; log stream as channel
internal/gamelog      parse log lines into typed events (join, hwid, exit,
                      rename, chat, map start, rcon command, other)
internal/instance     one managed server: RCON client + poller + live state
                      (players, game, rotation), mute tracker, ban
                      enforcement hook, per-server log ring
internal/fleet        registry of instances: load, add, update, remove,
                      start/stop their goroutines, summaries for the list
internal/runtime      service control drivers: none, systemd (user/system);
                      docker later (Engine API over the unix socket)
internal/bans         ban store and matcher (HWID, SteamID, UUID, optional IP)
internal/updates      manifest poller, per-server comparison, update-when-empty
internal/history      player sessions and the daily moderation log
internal/store        SQLite (modernc.org/sqlite, pure Go) or PostgreSQL (pgx) with migrations
internal/auth         single admin: password hash, sessions, login throttle
internal/api          HTTP JSON API + SSE streams, embeds web/dist
web/                  Vue 3 + TypeScript + Vite + Tailwind CSS 4 + vue-i18n
```

### Scale

- 120 servers = 120 RCON connections from one process: cheap in Go.
- Polling per server: players every 5 s, `GameInfo` every 10 s, `ServerInfo`
  and `Rotation` every 60 s; start times are jittered so polls spread out.
- The fleet list never fans out RCON calls per request: it reads cached state.
- One SSE stream per browser tab (`/api/events`) pushes changed server
  summaries and, with `?server=<id>`, that server's detail and log lines; the
  UI reconnects with new parameters when it navigates. Open streams end when
  their session is revoked or expires.
- Storage: SQLite in WAL mode (default) or PostgreSQL 15+, chosen at start (`docs/database.md`). `Store.DB` is a
  `*sql.DB` either way and every query is one text for both: the PostgreSQL connector (`internal/store/pgdriver.go`)
  turns `?` into `$n` and bool arguments into 0/1, and takes an advisory lock at the start of every transaction (SQLite
  lets one writer in at a time and the code relies on it). What cannot be one text (the JSON list of `json_each`,
  insert-and-return-the-id, unique violations, the oldest row) is one helper in `internal/store`. The schema has a
  PostgreSQL baseline equal to SQLite's at version 12; every later migration has a text for both. Case-insensitive
  names use the collation `nocase` (ICU), every other text column `COLLATE "C"`. One commander per database (a
  session advisory lock); the key files stay in the data directory and their check values are kept in `settings`.
- A database that does not answer is never read as "none": see "When the database does not answer" in
  `docs/database.md`.
- Log lines are batched.

### Bans

The panel keeps its own ban list instead of the game's `KickBan`, because the
game cannot unban over RCON and its format is unknown.

- A ban has identifiers (HWID, SteamID, UUID, IP, last name), reason, scope
  (one server or all), optional expiry, created time.
- Enforcement: on every join/HWID event, and on each player poll, the panel
  matches the player against active bans and kicks with the ban reason.
- The hit counter of a ban counts returns, once per visit: a repeated join line,
  a lost connection or a restart of the commander does not begin a new visit
  (its start then comes from the history). A visit that began before the ban
  reached the server (ban made, or server tagged) is not counted. When a server
  got a tag is kept in memory only, and a repeated join line begins a new row
  in the history, so after a restart the visit seems to begin with that line.
- After a restart the identifiers of who is on the server come from the open visit
  in the history with the same number, name and address, and the bans are checked
  with them at once: a ban that is there already kicks at the first player list,
  also in the rare case that somebody else with that name, number and address came
  while the commander was away. They are lent until the log gives identifiers. If
  one agrees, they are hers. If none does, she loses all that was lent and keeps
  what the log said of her; the session in the history ends as it is and she gets
  one of her own. An HWID or SteamID that differs proves somebody else, who begins
  a new visit for the hit counter too. A UUID decides only when there is neither to
  compare. The price: two people on one computer with the same name, address and
  number, of whom only the UUID differs, count as one, so a ban on the SteamID of
  the first can hit the second. The same holds for a visit taken over after a lost connection.
- IP matching is opt-in per ban: behind NAT many players share one IP (on the
  home server every LAN player shows as the router).
- Unban takes effect at once. Expired bans stop matching by themselves.
- Banning from a player row takes the identifiers the panel has seen for that
  player (join line + HWID line). The game reuses player IDs, so history is
  used only for the open session of the same name. With nothing but an IP
  known, the ban is refused (`no_identifier`) unless the admin asks for
  `matchIp`; only `POST /api/bans` with an explicit IP implies IP matching.

### Mutes

The server has no mute state; the panel follows every TextMute/TextUnMute in the
RCON log (from the panel or any other admin), forgets a player on exit and lifts
all mutes when a new map starts (mutes last one round).

### Updates

- Poll the manifest every 15 min (and on demand). Compare each server's build.
- A server can have an update command (shell command, run with no shell
  interpolation of user data) and a flag "update automatically when empty".
- Restart and update can be queued "when empty": run as soon as the server
  has zero players, i.e. two polls in a row returned a player list (header
  row with an ID column) with no player.
- What a person queued survives a restart of the commander: one row per server
  in the settings table (`pending-action:<server id>`), written before the
  action counts as queued, removed with a cancel, a stop and the server.
  There is no time limit. The code is `internal/instance/pending.go`.
  - It starts at most once: the row goes first, then the emptiness is checked
    again, then the action begins. A commander that ends in the middle does not
    repeat it: a second restart or update hours later would be a surprise,
    a missing one is seen and queued again.
  - After a restart it needs the same two empty polls. It is dropped, with a
    log line and an audit row, when its reason is gone: the address, the service or
    (for an update) the update command is not the one it was queued for, the
    game runs a newer build than when the update was queued, or the service
    was stopped. An admin's stop drops it at once; a service that was not
    running when the commander started drops it only if it is still `inactive`
    5 minutes later, so a host that boots the commander before the game keeps it.
  - Whether the game was restarted by other means is not checked: a restart
    queued before the host rebooted runs once more when the server is empty.
    An update queued while the game was offline has no build to compare with: if
    the game is updated by hand while the commander is down, it is updated once more.
  - The account that queued it must still be able to log in and hold the
    permission when it starts (a token: be live; a right through a provider
    group: the group still valid). If not, it is dropped. If the database cannot
    say, or the bindings in memory are stale, it waits. For an
    account of a login provider whose refresh fell due while the commander was
    not running it waits for the first try, whatever the right comes from: the
    account may be closed by now. If its groups ran out as well it waits until
    the provider answers. Both end 3 hours after the start. An identity without
    a refresh token cannot be asked: what is known decides, and its action is
    dropped once its groups expire.
  - A cancel wins until the action begins; after that it is refused.
  - The audit log gets the start or the drop under that account.
- The automatic update is not stored: its flag queues it again.
- An automatic update is queued once per target build. After a failure or a
  cancel it waits for a newer build instead of looping (until the commander
  restarts).
- The update command is a program the panel runs as its own user, and anyone
  logged in as the admin can set it. Treat panel access as shell access as
  that user. `-update-command-dir` limits the program (argv[0]) of an update
  command set through the API to one directory; the operator's `-seed-server`
  is exempt.
- For a game server under Wine there is an example in `deploy/wine-update/`
  (`docs/wine-update.md`): it patches a copy in a systemd unit of its own and
  swaps it in. Its time limit must stay below the 45 minutes the panel gives a
  stop and an update together (`updateTimeout`).
- Goroutines an instance starts (pending actions, kicks, unmute) belong to the
  instance: removing or reconfiguring a server cancels them, kills a running
  update command and, if the game was stopped for the update, starts it again.

### Privacy mode

Done in the UI so a stream never shows the raw value: a `Sensitive` component
for known fields and a masker for free text (IPv4, IPv6, HWID, SteamID hex,
UUID). The switch is in the menu on a phone and in the sidebar on a desktop
(Alt+P there), remembered per browser.

### Auth

- Accounts, roles and scopes: every person has an account; roles (built-in
  Viewer, Moderator, Admin, Super admin, and custom ones) are bound to accounts
  per scope (all servers, chosen servers, or servers with a tag). Every route
  declares the permission it needs; the catalogue and the built-in roles are
  in `internal/rbac`, the rules for each endpoint in [`api.md`](api.md).
  Users, roles, access check and the audit log are managed in the UI; further
  accounts come by invite link (single use, 7 days, shown once, no e-mail).
- First start, the default: with no account yet the panel writes a one-time
  setup code to `<data>/setup-code` (mode 600) and logs only its path. The
  setup page of the UI asks for the code, a username and a password, creates
  the first account as Super admin for all servers, deletes the file, and is
  gone for good once any user exists (an account of any kind closes it; while it
  is open, provider logins are refused, so no account can appear before the
  owner's). An install that already has accounts never shows it.
- First start, the alternative for containers and Kubernetes Secrets: the
  operator supplies the first password as a file
  (`-initial-admin-password-file` / `PANEL_INITIAL_ADMIN_PASSWORD_FILE`, or
  the systemd credential `initial-admin-password`). It is read only while no
  account exists and creates user `admin` (Super admin) with that password; a
  missing, empty or too short file is a startup error (no silent fallback).
  The password is deliberate, so no setup code is written and the "change your
  password" banner stays off. One trailing newline is trimmed. The value is
  never logged or returned.
- Password hash: bcrypt. Session cookie: random 32 bytes, HttpOnly,
  SameSite=Strict, Secure when served over TLS. Every write needs the
  `X-Panel: 1` header and a same-origin `Origin`.
- Login throttling (details in `docs/api.md`): per client, per (username,
  client) pair and per username, in fixed-size tables that never evict;
  attempts are counted before the password is checked, so parallel requests
  cannot get more tries, and at most four password checks run at once
  (two more for browsers with a device cookie). Behind
  a reverse proxy every client has the proxy's address unless the operator
  names it with `-trusted-proxy` (CIDRs/IPs); only then are `X-Forwarded-For`
  (nearest untrusted entry) and `X-Forwarded-Proto` believed.
- `Host` is checked on every request against `-allowed-hosts` (default: listen
  host, `localhost`, `127.0.0.1`, `::1`; `*` allows any), which stops DNS
  rebinding. Listening on a wildcard address needs the public name here.
- The protocol has no command ids, so a late answer would be taken for the
  answer to the next command. A caller who gives up (a closed browser tab, a
  request that ends) gets his answer at once, but the command keeps its place:
  nothing else is sent until its reply came, its `CommandTimeout` ran out or the
  connection ended, and only that timeout drops the connection (it is then
  re-established; mutes and the like are forgotten). A write command whose
  caller gave up may still take effect, so the API writes the audit row for
  every kick, action and console command that was sent, with the outcome
  ("caller left; the command may still have run"). The command keeps the slot
  for up to one `CommandTimeout`, so a kick queued behind an abandoned command
  can be delayed by that long. A connection the panel drops itself this way
  does not lengthen the reconnect wait and does not count as a stable one
  (`StableAfter` counts only drops by the server).
- A server's stored RCON password is sent only to the host and port it was
  entered for: PATCH of `host` or `rconPort` needs the password again.
  `passwordFile` through the API only inside `-password-dir`, one line, at most
  256 bytes; without that flag the API takes no `passwordFile`. The operator's
  `-seed-server` may name any file.
- Server RCON passwords are stored sealed in the database (`servers.password_enc`,
  AES-256-GCM, key file `server-password-key`, bound to the server id) and never
  returned by the API. One that cannot be opened is never sent: the server stays
  offline with that reason, the others work; a server may instead point to a password file.

### Layout

Below 1024 px the UI is a phone app, from 1024 px a desktop app. The same views
serve both; `useWide()` picks the branch where the structure differs.

- **Shell:** one 44 px top bar (back, title, page actions; the privacy sign only
  while the mode is on, its switch is in the menu) and a 50 px tab bar (Servers,
  Bans, Updates, Menu). Everything else is a page under `/menu`, so back, reload
  and links work there too.
- **Lists:** one card with rows of 44 px (one line) or 54 px (two lines). A row
  shows what is needed to pick it; a tap opens a sheet with the rest and the
  actions. One sheet per list (`usePicked`), not one per row.
- **Filters:** search stays visible, all other filters sit in one sheet behind
  an icon that shows how many are active.
- **Server page:** status in one row that opens, four tabs, the rest under
  "More". Chat, log and console fill the screen (`usePageFill`).
- **Sizes:** what is drawn and what can be hit are separate tokens in
  `web/src/style.css`: controls are drawn 36 px high (`--ctl`) and hit at 44 px
  (`--tap`) on touch screens; inputs are 40 px with 16 px text, because iOS
  zooms into anything smaller.
- **Back:** with a sheet or dialog open, a step back closes it and stays on the
  page (`web/src/lib/openDialogs.ts`; every `Dialog.vue` takes part).
- **Closing a dialog** is a request: Escape, the backdrop, "back" and the button
  only emit `update:modelValue`, and the page decides (`Dialog.vue`).
- **Actions in a sheet:** what cannot be undone (ban, kill) stands apart at the
  end and asks first; a tap next to mute must never be one of them.
- **Theme:** follows the system until the user picks light or dark under
  Display; the choice wins (`web/src/lib/theme.ts`, `web/public/theme.js`).
- **Sheets:** never `flex-1` in a dialog that has only a `max-height`: iOS
  collapses it. `web/src/lib/flexHeight.test.ts` checks this.

#### Desktop

From 1024 px. Classes in `web/src/style.css` ("Desktop building blocks"), in
px, because the root size is 15 px. Servers, players, bans, users, the audit log
and the history of a server are tables here.

- **Shell** (`AppSidebar.vue`): no bar across the top. The sidebar is a 56 px
  icon rail below 1280 px and 224 px wide above, where Ctrl+B collapses it
  (remembered). Its list scrolls, its foot never does. Every icon has a name
  and a tooltip (`v-tip`: 500 ms on hover, at once on focus, Escape closes).
  Notices stand at the lower edge, so they never push the content down.
- **Height:** the first table row starts at 140 px or less at 900 px height,
  with a notice showing: head 40 px, tabs, toolbar, table head. Rows are 40 px,
  controls are drawn 32 px. A touch laptop (`any-pointer: coarse`) hits 44 px;
  what is drawn stays.
- **Three looks:** navigation is underlined or tinted (`.dtabs`, `.side`), a
  filter is a segmented control (`.dseg`), an action has a border (`.ctl`).
- **Width:** a table uses all of it, forms and text do not. A page that brings
  its own edges calls `useBareMain`. The page never scrolls sideways.
- **Table** (`DataTable.vue`, rules in `lib/dataTable.ts`): give it the rows
  already filtered, sorted and cut into pages. Heads sort. A click or Enter
  opens a row; checkbox, Space or Ctrl+click select it, Shift+click and
  Shift+arrow a range, Ctrl+A the page. All rows are one tab stop. At most one
  visible action per row (slot `action`); all of them are in the row's menu,
  which is the context menu too (Shift+F10) and starts with the name of the row.
  A column with `from` shows only from that table width on. Cells do not wrap, so an IP never breaks;
  in the narrow pane a long IPv6 scrolls in its own line.
- **A page with a table** (`ListTable.vue`, `lib/tableState.ts`): search,
  filters, bulk bar, table, details and pages in one piece; a page gives the
  rows, columns, menu and details. The players come as one live list, which
  `PlayersTable.vue` cuts into pages itself (`toPage`); the open one is `player`
  in the address (`openAs`). `PageHeader` with `dense` is the 40 px head: title,
  help behind the info button, one filled action.
- **Lists the server cuts into pages** (`usePagedList`: bans, audit log,
  history): the API sends them from new to old and cannot sort. The audit log
  and the history therefore have no sortable heads and say "Newest first". The
  heads of the bans sort the page that is shown, and a line says so as soon as
  there are more pages. "Select all" is the page. Accounts and servers come
  complete, so there sorting, searching and "select all" cover all of them. While
  another page loads, when it failed, or when the search may not be sent, the
  rows are dimmed and the pager tells the page they are from. In private mode a
  masked column sorts by the masked text.
- **Crossing 1024 px** (`lib/crossing.ts`): the phone's list and the table hand
  search, filters and page to each other.
- **Details** (`DetailPane.vue`): beside the table, not modal, 360 to 480 px.
  Escape closes it and the focus goes back to the row; a second Escape clears
  the selection.
- **Address** (`lib/urlState.ts`): search, filter, sort, page, selection and
  open row are in the query (`useQueryWriter`). Opening, filtering, sorting and
  paging are steps for the back button; typing and selecting are not. Rows are
  named only by the short number the API gives them. A search text stays out
  unless it clearly is no part of an identifier (`shareable`: no digit, dot or
  colon, and a letter no hex number has in every word). A name from a link that
  does not pass is searched for and then taken out of the address. An actor of
  the audit log may stand there if the log itself has just named it. What an id
  may look like is in `KEY_FORMS`. Below 1024 px none of this is written.
- **Who it is** (`lib/pickedPlayers.ts`): the game gives the number of a player
  who left to the next one, so a number alone selects nobody. Who was picked is
  taken from the list shown at that moment (name, and time of joining to one
  second, as `CheckPlayer` in the API). The address is read only when the page
  opens or the server changes; "back" never brings an old selection back. For a
  reload the tab keeps number and time of joining in `sessionStorage`, no name
  and no identifier; a link from elsewhere selects nobody. The open details
  follow the same rule, except that a link to a number the tab does not know
  opens whoever has it.
- **Several at once** (`BulkRun.vue`, `lib/bulk.ts`; `BulkPlayers.vue` for
  players): the bar takes the
  place of the filters. Only what the user may do on this server is offered,
  each player is one normal API call, one after the other, so permission,
  limits and audit apply to each. The question names the number of players; the
  result names those that failed and why. Only selected rows that are visible
  under the filter count. Closing the dialog while it runs stops the run and shows
  how far it came; closing it again does not wait for the request on its way, and
  a message tells the end, as when the page goes. A held Enter or a
  double click never confirms or stops one. Making admins is never offered for
  several. Bans can be lifted together. Servers (`lib/serverActions.ts`, the
  rules of the server's own page) can be started, stopped, restarted and queued
  together. The question says how many of the selected ones are left out because
  the action does not apply, the right is missing or an update has no command;
  restarting several never starts one that is stopped. Stopping and restarting always asks, for one server
  too, with the number of players who are on at that moment. Without its RCON
  connection, and until the first player list after it, the API sends 0 players
  for a server that may well be full, and `playersKnown: false`: the question
  calls that number unknown (`crowdLines`), and where players are shown stands a
  dash. Right before each request the list of servers is read from the API (a
  hidden tab has no stream; the detail would be an entry in the audit log), and
  the server is left out by name when its state has changed, when it was confirmed
  as empty and is not or may not be any more, when its number was unknown and is
  not 0 now, or when an update has no command. A run stopped while that answer is
  on its way sends nothing more. The server's own page sends through the same
  function (`lib/serverRun.ts`).
- **Keys** (`lib/shortcuts.ts`): Ctrl/Cmd+K opens the palette
  (`CommandPalette.vue`), `?` the list of all keys. A page adds its commands
  with `useCommands`, and the palette lists them by itself. Keys do nothing
  while a field has the focus or a dialog is open. Two exceptions: Alt+P works
  everywhere (`always`), Ctrl/Cmd+K in a search field too (`inSearch`).
  Single-key shortcuts can be switched off.
- **Menus, popovers, tooltips** are in the top layer and placed by
  `lib/place.ts`, so a scrolling box never cuts them off.
- **Direction:** see "Direction" below.

### i18n

All user-facing strings live in `web/src/locales/<lang>.json`. The API never
returns sentences: errors are codes plus parameters (`{"error":{"code":
"player_not_found","params":{...}}}`) that the UI translates. Game log text
and chat stay as the game sends them.

### Direction

The direction is a property of the language: `"dir": "rtl"` in
`web/src/i18n/languages.json`. `setLocale` writes `lang` and `dir` to the
document, and `main.ts` waits for it before it mounts the app, so the first
thing drawn already has them, on the login and setup pages too.

- **Layout:** logical classes and properties only (`ms-`, `pe-`, `start-`,
  `text-start`, `border-inline-start`). `web/src/lib/direction.test.ts` fails on
  a physical one; the few that are really physical stand there with a reason.
- **Icons** that point along the line are mirrored by one rule in `style.css`
  (chevrons, log in and out, undo, send, panels). Play, clock, check, refresh,
  the Enter key, brands and flags are not.
- **Foreign text** (names of players, servers, maps and roles, reasons, chat)
  stands in `dir="auto"` or `<bdi>`. A line that is cut off gets `dir="auto"`
  itself, so a Latin name loses its end and not its start. In a message the
  parameters are isolated in one place, when an rtl locale is loaded
  (`i18n/bidi.ts`); a text joined in a script uses `iso()` and `isoList()`.
  All of this does nothing in the other languages.
- **Characters that turn text** (overrides, embeddings, an isolate without its
  partner) are taken out of a name, a reason, chat and log lines where they are
  shown, in every language: `bidiSafe()`, which `t()` does for its parameters and
  `iso()` and `<MaskedText>` do by themselves. The marks LRM, RLM and ALM stay. The
  value itself is not changed.
- **A search compares what can be seen:** the typed text and the name both without
  the characters that take no room (marks, joiners and variation selectors too),
  in the browser with `searchText()`, on the server with `textsafe.Needle`. The
  two rules are checked against `internal/textsafe/testdata/seen.json`. A typed
  text of nothing but such characters is looked for as it is on the server. In
  privacy mode `searchesSensitive()` decides whether a text may be sent.
- **A value that is copied, saved or sent holds no isolating characters.**
  When a message becomes a value (the name of a copied role), it goes through
  `plainText()`.
- **Always from left to right:** log and console, `.mono`, `code`, `kbd`,
  addresses, identifiers, versions, `28/32`, and the fields for such values.
- **Digits** are 0 to 9 in Arabic too (`"intl": "ar-u-nu-latn"`), as in the game.

## Approaches considered

1. **Keep the single binary, add multi-server in place.** Fast, but one file
   with HTML in a string cannot grow into a maintainable open-source project.
2. **Central commander plus a helper program on every game-server machine.**
   Such a helper (often called a "host agent": a small background service, not
   AI) would let the commander start, stop and update servers on other
   machines too. Not chosen: moderation needs only RCON, and a helper with
   control over other machines is a second program to install, secure and
   update on every host. Should it ever be wanted, it plugs in as one more
   runtime driver (`internal/runtime`, next to `none` and `systemd`) and gets
   its own design and security review first.
3. **One Go binary with packages, SQLite, embedded Vue UI** (chosen). Simple to
   run (one file, one data dir), scales to hundreds of servers over RCON.

## Decisions left to the builder

Component library and icon set, exact page layout, colours within the dark
theme, test tooling beyond `go test` and Vitest.
