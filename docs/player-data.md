<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Player data: what is stored, for how long, how to remove it

This page lists what the commander keeps about players and about the people who use it, where, and what you can do
about it. It describes the program; it is not legal advice. **You, the operator, decide why and how long this data
is kept and are responsible for it** (in the EU: the controller under the GDPR). The program never sends any of it
anywhere; everything stays in your database and your backups.

Everything below is in the database: `<data>/panel.db` on SQLite, or the PostgreSQL database. It is **not
encrypted**; protect it and every copy of it like a password. Only the secrets in it are sealed (the RCON
passwords, second factors, login providers: [database.md](database.md)).

## What is stored

| Table | Holds | Kept |
|---|---|---|
| `player_sessions` (player history) | One row per visit of a player to a server: name, team, join and leave time, **IP address, hardware id (HWID), UUID, SteamID** | Row for ever. The four identifiers are cleared by the retention job (below) |
| `modlog` (moderation log) | Lines of the game log that matter for moderation (`chat`, `player`, `admin`, `vote`, `map` and the panel's own actions) as text, per server and day. The text names players and holds what they wrote in chat. New rows hold **no IP address, hardware id, UUID or SteamID**; rows written by version 0.2.0 and older do | For ever, unless a retention is set: then its job deletes the rows older than that |
| `bans` | Name, hardware id, SteamID, UUID, IP address (if the ban matches it), reason, who banned, when, hits | Until you delete the ban. Lifting a ban keeps the row. **The retention does not touch bans** |
| `audit` | One row per action of a person or the program: who (account name), what, target, detail. A `login` row has the **IP address** the person logged in from as its target. Rows about admin rights in the game name the player; rows about a kick or ban hold the player's number on the server | For ever (no age limit) |
| `users`, `identities`, `passkeys`, `totp`, `recovery_codes`, `api_tokens`, `auth_sessions` | The accounts of the people who use the commander: user name, display name, password hash, the id and groups from a login provider, passkeys, sealed second-factor secrets, hashes of tokens and sessions, last login time | While the account exists; deleting the account removes its user row, identity, passkeys, second-factor secrets and invites (not its entries in `audit`) |
| `servers` | The servers, with the RCON password sealed (`password_enc`; key file `server-password-key`) | Until you delete the server |

The log file of the program (standard output, `journalctl`) is not part of this: it holds start and error lines, not
the player history.

## How long: the retention setting

By default **nothing is deleted**: the identifiers stay in the player history for ever. Set a number of days and a
job, at start and then every 24 hours, clears IP address, HWID, UUID and SteamID of every finished session that
ended before that many days ago. The rest of the row stays (name, team, server, times), so history and statistics keep
working. The rows of the moderation log older than that are deleted. Sessions that are still open, bans and the audit log
are left alone. Each run that cleared something writes an `identifiers.purge` audit row with the number of rows,
also when the program is stopped in the middle; the next start does the rest.

- In the web interface: **Administration, Privacy: retention**: days, 0 means for ever, at most 3650.
- In the configuration file: `settings.identifierRetentionDays` ([config.md](config.md)); while the file has it, the
  interface shows it as owned by the file.

Pick a number you can justify (90 days is a common starting point for moderation). Old identifiers in **backups**
stay there until the backup itself is deleted: delete old backups on a schedule too.

## Backups and other copies

A backup of `panel.db`, a PostgreSQL dump, and the file `panel.db.pre-rbac` (a copy of the database made once, before
the update that introduced accounts and roles) hold everything above as it was then; one made before
the RCON passwords were sealed holds them in clear text. The retention and any removal
you do below do not reach them. Make backups readable by their owner only (database.md, *Backup and restore*), keep
them as short a time as you can, and delete `panel.db.pre-rbac` when you no longer need to go back that far.

## Removing one person today

There is no button for this yet. With the commander **stopped** and a backup made, run these on the database,
once with the player's name or ids in place of the examples. They need the `sqlite3` program (on PostgreSQL use
`psql` with the same statements, `ILIKE` instead of `LIKE` if you want to ignore case).

```sql
-- the history: remove the rows (or, to keep the statistics, set the five columns to '')
DELETE FROM player_sessions WHERE steam_id = '76561190000000000' OR hwid = 'ABCDEF' OR uuid = '...' OR ip = '203.0.113.7' OR name = 'PlayerName';
-- the moderation log: lines that name the player
DELETE FROM modlog WHERE text LIKE '%PlayerName%';
-- bans of the player (a ban that is still needed should stay)
DELETE FROM bans WHERE name = 'PlayerName' OR steam_id = '76561190000000000';
-- the audit log: rows that name the player or hold the address
DELETE FROM audit WHERE target IN ('PlayerName', '203.0.113.7') OR detail LIKE '%PlayerName%';
```

**Leave out every condition you have no value for** (never write an empty text there: `hwid = ''` matches everybody whose
identifiers were cleared), and use the name alone only when it is unusual: others can have the same name, and
`LIKE '%Max%'` also finds "Maximilian". Check with a `SELECT` using the same `WHERE` before each `DELETE`. Deleting a ban lets the player join again. The
same person may appear under several names or addresses; search for each. Then deal with the copies in the previous
section. To remove a person who uses the commander, delete the account in the web interface and then their rows in
`audit` the same way (the `actor` column holds the account name).

## Who can see it

It stores what the game server's log and RCON answers tell it. People who open the screens or the API see the
identifiers only with the permission `players.view_identifiers` on that server; without it they get opaque keys.
