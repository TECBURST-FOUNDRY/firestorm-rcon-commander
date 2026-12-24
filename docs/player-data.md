<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Player data: what is stored, for how long, how to remove it

This page lists what the commander keeps about players and about the people who use it, where, and what you can do
about it. It describes the program; it is not legal advice. **You, the operator, decide why and how long this data
is kept and are responsible for it** (in the EU: the controller under the GDPR). The program sends none of it anywhere,
with one exception that is off until an administrator switches it on: **chat moderation** sends what players write in the
chat to a scoring service you run (see *Chat moderation*, below, and [chat-moderation.md](chat-moderation.md)). Everything else stays in your database and your backups.

Everything below is in the database: `<data>/panel.db` on SQLite, or the PostgreSQL database. It is **not
encrypted**; protect it and every copy of it like the RCON passwords, which are in it in plain text too
([database.md](database.md)).

## What is stored

| Table | Holds | Kept |
|---|---|---|
| `player_sessions` (player history) | One row per visit of a player to a server: name, team, join and leave time, **IP address, hardware id (HWID), UUID, SteamID** | Row for ever. The four identifiers are cleared by the retention job (below) |
| `modlog` (moderation log) | Lines of the game log that matter for moderation (`chat`, `player`, `admin`, `vote`, `map` and the panel's own actions) as text, per server and day. The text names players and holds what they wrote in chat. New rows hold **no IP address, hardware id, UUID or SteamID**; rows written by version 0.2.0 and older do | For ever, unless a retention is set: then its job deletes the rows older than that |
| `bans` | Name, hardware id, SteamID, UUID, IP address (if the ban matches it), reason, who banned, when, hits | Until you delete the ban. Lifting a ban keeps the row. **The retention does not touch bans** |
| `audit` | One row per action of a person or the program: who (account name), what, target, detail. A `login` row has the **IP address** the person logged in from as its target. Rows about a ban or kick, and about admin rights in the game, name the player | For ever (no age limit) |
| `chat_checks` | Only with chat moderation: one row per chat message that was taken in, with the messages around it (name, team, text after identifiers were cut out of it, seconds), the answer of the scoring service, and the decision of the person who looked at it | Until the expiry date the service gave (shorter when the retention above is shorter); a message the service flagged waits for a decision however long that takes, and is kept 30 days after scoring once decided (at least a day after the decision). Details under *Chat moderation* |
| `chat_check_authors` | Only with chat moderation: for each message of a check the author keys of its writer (pseudonyms, not names), so the checks of one person can be found and deleted | With its check |
| `chat_sources` | One random name per server, sent instead of the server's own name | While the server exists |
| `chat_deletions` | Deletions that still have to reach the scoring service: the author keys or the check ids of a person who was removed | Until the service confirmed them, then 30 days |
| `users`, `identities`, `passkeys`, `totp`, `recovery_codes`, `api_tokens`, `auth_sessions` | The accounts of the people who use the commander: user name, display name, password hash, the id and groups from a login provider, passkeys, sealed second-factor secrets, hashes of tokens and sessions, last login time | While the account exists; deleting the account removes its user row, identity, passkeys, second-factor secrets and invites (not its entries in `audit`) |
| `servers` | The servers, with the **RCON password in plain text** | Until you delete the server |

The log file of the program (standard output, `journalctl`) is not part of this: it holds start and error lines, not
the player history.

## How long: the retention setting

By default **nothing is deleted**: the identifiers stay in the player history for ever. Set a number of days and a
job, at start and then every 24 hours, clears IP address, HWID, UUID and SteamID of every finished session that
ended before that many days ago. The rest of the row stays (name, team, server, times), so history and statistics keep
working. The rows of the moderation log older than that are deleted. Sessions that are still open, bans and the audit log
are left alone. Each run that cleared something writes an `identifiers.purge` audit row with the number of rows.

- In the web interface: **Administration, Privacy: retention**: days, 0 means for ever, at most 3650.
- In the configuration file: `settings.identifierRetentionDays` ([config.md](config.md)); while the file has it, the
  interface shows it as owned by the file.

Pick a number you can justify (90 days is a common starting point for moderation). Old identifiers in **backups**
stay there until the backup itself is deleted: delete old backups on a schedule too.

## Backups and other copies

A backup of `panel.db`, a PostgreSQL dump, and the file `panel.db.pre-rbac` (a copy of the database made once, before
the update that introduced accounts and roles) hold everything above as it was then. The retention and any removal
you do below do not reach them. Make backups readable by their owner only (database.md, *Backup and restore*), keep
them as short a time as you can, and delete `panel.db.pre-rbac` when you no longer need to go back that far.

## Chat moderation: what leaves the program

Switched off (the default), nothing below applies. An administrator switches it on in the administration settings by
giving the address and the key of a scoring service of their own. From then on, for each message a player writes in the
chat (not the server's own messages), the program sends the service **the message and the messages around it** (at most
three before and two after it, never more than five minutes apart), and **author keys**.

- The text first loses addresses, hardware ids, UUIDs and SteamIDs (the same cutting the moderation log uses), and the names
  of the players who were on the server are replaced by a number, so a name is not sent. What a person writes about
  themselves in words stays in the text.
- An author key is a pseudonym of a person's UUID and of the SteamID (the hardware id only when a person has neither): 32 hexadecimal
  digits made with a secret that stays in your data folder, so nobody can compute it from a UUID without that secret. It is
  **lasting**: the same person has the same keys for ever. It is sent so that the person's data can be deleted again. The
  service never gets a name, an IP address or the time of a message.
- A message that a person looked at in the commander and decided on is kept by the service **for training, without a time
  limit, together with the lasting pseudonym of its writer**. Deleting the person's author keys at the service is the only
  way to take it back; this is the reason for the removal below. How long the service keeps messages nobody looked at is
  its own setting.
- The program keeps its own copy (the table `chat_checks`) as the table above says, and the answers of the service.
- A service that is not reachable gets the messages later, for a while; after that they are dropped.

## Removing one person

A Super admin removes a person with two routes of the API ([api.md](api.md), *Removing a person's data*; the history has a
button "Remove player data" on every entry, the offline player sheet has it too, and the page "Privacy: retention" looks a person up by one typed value): a **preview** and the **removal**. It needs the permission `players.erase` (only Super admin, from a
scope-all binding, never an API token) and a fresh login.

1. Start from a row of the history or from one typed value: a UUID, a hardware id or a SteamID (decimal SteamID64, `0x...`,
   `STEAM_0:1:n` or `[U:1:n]`).
2. The preview lists every UUID, hardware id and SteamID that shares a session with the start, with the names, the visits and
   **what links it**. The same UUID or SteamID is selected; a link through a hardware id is shown but not selected, because a
   player can send any text as hardware id and would take other people with it. **A name or an IP address never links anybody.**
   Pick the identities to remove, check the counts, and confirm; the removal refuses (`409 changed`) when the data changed
   since the preview, and (`409 player_online`) while one of the sessions is open.
3. The removal first waits until the events the servers reported are written (`503 internal` with `Retry-After` when that takes too long), and refuses while a server holds the person (`409 player_online`). It then holds the chat moderation (nothing is sent, nothing is taken in), forgets the person in its memory, and then, in
   **one transaction**, queues the deletions at the service and removes the rows here, so that both happen or neither. After
   it the live logs lose the lines too.

What it removes:

- the **sessions** of the player history that hold a picked UUID or SteamID, and those that hold a picked hardware id and no
  UUID or SteamID that is not picked as well (somebody who only shares a hardware id with the person stays, unless you pick his
  UUID or SteamID too);
- the lines of the **moderation log** that name the player by the structured player reference of the game (`<team>,<number>,<name>`,
  where the game writes a player: a message he wrote, his joining, leaving and name changes, a vote he started), on that
  server, within the time of an erased session. A name that only looks alike, another player with the same name or the same
  number at another time, and a name that contains the name are not touched, nor is a line that the next player who got the
  same number at the moment the person left could own as well;
- in the **audit log** the rows stay, as the log is a record of what people did; where a row about a player action names
  the player (the rights handed out in the game), the name becomes `[removed]`, in the rows of the same server and time. The
  row of the removal itself holds only counts;
- the **bans** that hold a picked UUID or SteamID (or a picked hardware id and nothing else of that kind), only when you ask for it (the person can join again). A ban
  that holds only a name or an address is not recognised as theirs and stays;
- every **chat check** in which one of the person's author keys stands, also as the context of somebody else's message,
  with its rows of authors; checks that were not sent yet are dropped;
- at the **chat moderation service**: the deletion of the person's author keys, and of the keys that stand next to one of them
  for the same author in a check, and of every check that was on its way or under way. The deletions are kept in
  `chat_deletions` and repeated until the service confirms them; the settings page shows the ones it refused. The record
  of a delivered deletion, with the keys in it, stays for 30 days. Nothing is queued when no service was ever set up.

What it does **not** reach:

- **backups** and every other copy of the database ([Backups and other copies](#backups-and-other-copies)), and the program's
  own log file;
- what **other people** wrote: their chat lines that mention the player (by name or by number), lines of the panel and of the
  game console that carry a name or number as text (`> kick 12`), announcements, and audit rows whose text only mentions the
  name. Such text has no structured reference, so it cannot be recognised as the player's without taking somebody else's;
- the **number** in an audit row of a player action (and the server and the time): the person is not named, but the row is
  not changed either;
- identifiers that the retention above **already cleared**: a row without identifiers is found only by its row, and a
  typed value that no row holds is still sent to the service as a deletion of its author keys;
- bans by name or address, and hardware ids that other people also sent: those are other people's data until you pick them;
- the **memory** of the running program: the log view of a browser that is open keeps the lines it already got, and the
  program remembers the identifiers of players who left until it is restarted;
- what a model has already **learned** from a message the service kept for training: a deletion removes what the service stores
  under the keys, not what was learned from it before.

### Without the program

Only when the program cannot run, and only for what a database statement can recognise exactly. These two statements remove
the sessions and the bans that hold one identifier; the moderation log, the audit log and the chat tables cannot be handled
this way (the author keys are made with a secret of the program), so use the removal above for a complete job. With the
commander **stopped** and a backup made; they need the `sqlite3` program (on PostgreSQL `psql`, same statements). Check each
with a `SELECT` using the same `WHERE` first, and **never write an empty value**: `hwid = ''` matches everybody whose
identifiers were cleared.

```sql
-- the history: the sessions that hold the SteamID (as the game writes it) or the UUID
DELETE FROM player_sessions WHERE LOWER(steam_id) = '0x0110000100abcdef' OR LOWER(uuid) = 'uuid-in-lower-case';
-- the bans that hold it; deleting a ban lets the player join again
DELETE FROM bans WHERE LOWER(steam_id) = '0x0110000100abcdef' OR LOWER(uuid) = 'uuid-in-lower-case';
```

To remove a person who uses the commander, delete the account in the web interface; its rows in `audit` hold its name as
text in the column `actor` and stay unless you edit them.

## Who can see it

It stores what the game server's log and RCON answers tell it. People who open the screens or the API see the
identifiers only with the permission `players.view_identifiers` on that server; without it they get opaque keys.
