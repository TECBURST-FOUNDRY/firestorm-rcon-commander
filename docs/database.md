<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Database: SQLite or PostgreSQL

The commander runs on one of two databases, nothing else.

- **SQLite** is the default and needs no setting. One file, `<data>/panel.db`, next to the key files. Choose it for
  one host, one commander and the simplest backup. The file and its side files are made readable by the owner only
  (mode 0600) and corrected at every start; the start logs a warning when the data folder itself is open to other
  accounts (`chmod 700` it). One commander per data folder: it holds the lock file `panel.lock` in it while it runs
  (the system drops the lock when the process ends, however it ends), and a second commander on the same folder is
  refused with "the commander is already running with this data folder". The recovery commands do not take the lock.
- **PostgreSQL 15 or later** is for installs that already run one, want the database on its own host or in a
  cluster, or back it up with the tools they use for everything else. Choose it when the data directory is
  disposable (a container) and the database is not.

Every query of the program is one text that runs on both; `make go-test` and `make go-test-postgres` run the
tests on each.

## Choosing PostgreSQL

Give the URL through the environment or a file, never a flag (flags show in the process list):

| Way | Setting |
|---|---|
| a file | `-database-url-file /run/secrets/database-url` or `PANEL_DATABASE_URL_FILE` |
| the environment | `PANEL_DATABASE_URL` |

Both set is an error. The URL is `postgres://user:password@host:5432/database?sslmode=verify-full`. It is a secret:
the commander never logs it and never puts it in an error; a message names host, port, database and user only, and
the start logs one line saying which database it uses.

### Setting the database up

```sql
CREATE ROLE rcon LOGIN PASSWORD '...';
CREATE DATABASE rcon OWNER rcon;
```

- The user needs `CREATE` on its schema (`public` for the database owner, since PostgreSQL 15 other users have no
  `CREATE` on `public`): the first start creates the tables, the function `rcon_json_values` and the collation
  `nocase`. It needs no superuser and no extension.
- The server needs **ICU** support (`pg_config --configure` shows `--with-icu`; the official images have it): the
  baseline creates `CREATE COLLATION nocase (provider = icu, locale = 'und-u-ks-level2', deterministic = false)` for
  the four case-insensitive names (users, roles, providers, servers). Every other text column is `COLLATE "C"`,
  byte order like SQLite. Case-insensitive means Unicode-aware here (SQLite folds ASCII only).
- Use a direct connection or PgBouncer in **session** mode. PgBouncer in transaction mode is **not supported**: the
  commander holds session locks and takes a lock per transaction. The lock session is told apart by what the server
  says about it (`pg_backend_pid()` and the start time of the backend), not by what the connection announced, so a
  pooler that reports its own process number does not matter.
- Pool: 10 connections, closed after 30 minutes. A transaction waits up to 5 s for the writer lock (SQLite's
  `busy_timeout`).
- Deadlines: a connection attempt ends after 5 s (when the URL has no `connect_timeout`), a statement without a
  deadline of its own after 10 s, a transaction after 30 s. TCP keepalive and, on Linux, `TCP_USER_TIMEOUT` (20 s)
  make a connection that died without a word fail instead of hanging. Long jobs (the copy, creating the schema,
  the identifier retention) bring a longer deadline of their own; so does the search of the history (30 s for the
  whole search: a very large history can be slow to scan, and a search that takes longer is a 503). Nothing waits for
  ever: a database that does not answer is a 503 for the person asking, never a hung panel. Once the commander has
  found that the database does not answer (the check of the lock connection, every 5 s), every request that needs it
  fails **at once** (reads too) until it answers again, so that requests do not queue up one deadline after the other.
- The server is asked to end what the client cannot: the lock connection sets `tcp_keepalives_idle=15`,
  `tcp_keepalives_interval=5` and `tcp_keepalives_count=3` for its own session (a commander whose machine died does
  not leave a lock session behind for hours), and every transaction sets `idle_in_transaction_session_timeout` to
  60 s with `SET LOCAL` (a transaction cut off in the middle does not hold the writer lock for hours). Neither is a
  start-up parameter, so a pooler need not pass anything special on.

### What the start does

1. Waits up to 60 s for the database to answer (Compose starts both at once), logging why it waits. A wrong
   password or a missing database is not waited for.
2. Takes the lock that lets **one commander** use the database, waiting up to 30 s for an old instance to go; then
   it refuses with a clear error. Everything besides the database (login limits, sessions' open streams, game
   connections) is in memory, so two commanders on one database would each hold state the other cannot see. If the
   lock connection is lost, **writes answer 503 at once**, a transaction that is open then is not committed, and the
   lock is taken again (the old session of this commander may still hold it on the server's side; it is recognised by
   its PID and start time and ended with `pg_terminate_backend`; a session of anybody else is left alone). An outage
   of the database does not stop the program, it waits for the database. If somebody else holds the lock, the program
   stops. It also stops when the lock comes back and the database is not the one it left: at the start it writes a
   random holder value into the settings, and a database that holds another value now (another commander ran
   meanwhile, or the database was replaced by a backup from before this start) is a database whose bans, roles and
   providers differ from what the commander holds in memory; the program says so and stops, and the service manager
   starts it again with the current state. A backup made since the last start carries the same value and is not noticed: stop the
   commander before restoring into the database it uses. The recovery commands below do not need the lock.

   What stays open: a loss of the lock is found after at most 8 s (5 s between checks, 3 s for one), and a transaction
   that commits in that time is not stopped. That is the window in which a second commander could have taken the
   lock and a write of the first could still arrive; it is as short as the check allows.
3. Migrates the schema. A new database gets a baseline that equals SQLite's schema after migration 12 (recorded as
   version 12); later migrations carry a text for both databases. A database that is **newer** than the program (its stored
   version is higher than the last migration the program knows) is refused, on both databases, with a sentence that
   names both versions; an older program never writes into it. Start the newer program, or restore a backup.
   A database that goes away during the migration is tried again for as long as connecting left of the wait for the
   database; the wait for the lock does not count (the migration is one transaction). Before each new try the
   commander takes its lock again, and it ends without touching anything if another commander has it by then. Any
   other error of a migration ends the start at once.

### The data directory is still needed

`mfa-secret-key`, `provider-secret-key`, `server-password-key`, `identifier-key` and `config.yaml` stay in the data directory, also on
PostgreSQL. The keys seal the second-factor secrets, the provider client secrets and the RCON
passwords of the game servers, so **back them up with the
database**; without them those secrets cannot be opened. They do **not** make the database unreadable: the
player data (see [player-data.md](player-data.md)) is stored in it in plain text. Anyone who gets a copy of `panel.db`, a PostgreSQL dump or a backup can read it, and
with the key files the secrets too, so protect every copy like a password. To keep an empty or wrong directory from silently
replacing a key, the commander stores a check value of each key (a short HMAC) in the `settings` table when the key
is first used, and refuses to start when a key does not fit. The message names the file and says to restore it.
A key the commander has just made (the file was missing) is refused too when the database holds values sealed with
that file but no check value yet. `-accept-new-keys` starts anyway with a new key; then the second-factor secrets (those accounts must be reset with
`-reset-two-factor` and enrol again), the provider client secrets and refresh tokens, the RCON passwords (enter
them again for every server), or the opaque player keys are lost.

On SQLite the key files lie next to `panel.db` and have no check value: a missing one is made anew. The exception is
`server-password-key`: when it is missing while the database holds RCON passwords sealed with it, the start is refused
there too, with the same message and the same way out (`-accept-new-keys`). The message also names the other missing
key files that sealed something, and no new key file is made. A
`server-password-key` that is there but belongs to another database is not noticed at the start on SQLite: the servers
stay offline and say why.

### RCON passwords

The RCON password of a server is stored sealed (AES-256-GCM) in `servers.password_enc` with the key file
`server-password-key`, bound to the id of its server. The column `servers.password` is empty; it is what older versions
used. A server with a `passwordFile` uses the
file; a password that was given together with it is stored sealed all the same. A password that cannot be opened (another key file, a damaged value)
is never sent: that server stays offline, its log says why, and every other server works. Put the right key file back
(it must belong to the user the commander runs as, mode 0600; in the container image that is 65532:65532, so after a copy
made as root: `chown 65532:65532 server-password-key`) and restart, or enter the password again in the settings of the server.

**Updating from a version that stored them in clear text** (schema 13 and older):

1. Back up first, database and data directory. There is no way back to the older version without that backup: it
   refuses the changed database.
2. The first start makes `server-password-key` in the data directory (which must be writable) and seals all passwords
   in one transaction. An interrupted start leaves all of them as they were, and the next one does it. From now on the
   key file belongs in the backup.
3. The start then cleans the files of the database: on SQLite it rewrites `panel.db` (`VACUUM`) and empties the
   write-ahead log, on PostgreSQL it rewrites the table and its statistics (`VACUUM (FULL, ANALYZE) servers`). It gives up after 20 s, logs that and
   tries again at the next start. A database that was never used is left alone. SQLite needs free space of about twice
   the size of `panel.db` in the data directory for it. On PostgreSQL the rewriting keeps old rows that a transaction
   begun before the update can still see (a running `pg_dump`, a replication slot), and the commander cannot tell:
   update while none runs, or run the statement below once more afterwards. For a very large SQLite file do it by hand, with the commander stopped:
   `sqlite3 <data>/panel.db "VACUUM; DELETE FROM settings WHERE key='erase-clear-passwords';"`.
   On PostgreSQL: `VACUUM (FULL, ANALYZE) servers;` and `DELETE FROM settings WHERE key='erase-clear-passwords';`, while
   no `pg_dump` or other long transaction runs (it holds the rewriting up, or keeps old rows alive).
4. **Older copies still hold the clear passwords**: backups, dumps, volume snapshots, the write-ahead log archive of
   PostgreSQL, blocks of the disk that were not overwritten yet, and `panel.db.pre-rbac` if there is one (delete it).
   The commander makes no copy of its own before this step, because it would be one more. The only cure for those is to
   **change the RCON passwords** on the game servers and enter the new ones.

## Moving from SQLite to PostgreSQL

1. Create the database and user (above). Stop the commander.
2. Back up the data directory.
3. `rcon-commander -data DIR -database-url-file FILE -copy-sqlite-to-postgres`

It opens `DIR/panel.db` (migrated to the current version, with the RCON passwords sealed, otherwise only read; it takes the lock of the
data folder, so a commander that still runs on it makes the copy refuse), takes the instance lock of the target (a commander that runs on it
makes the copy refuse), copies every table into the **empty** PostgreSQL database in one transaction, sets the id
sequences after every id SQLite ever gave (also deleted ones), compares the row counts of both sides, prints them and
exits. It refuses a target that holds a user or a server. The list of tables comes from the schema, so a new table is
never forgotten. It also reads the key files of `DIR` and stores their check values in the same transaction, so the
first start of the target already knows the keys; it **refuses** when a key file is missing while the database holds
values sealed with it (restore the file first). Text that PostgreSQL cannot store (NUL characters, invalid UTF-8,
which SQLite accepted) is cleaned on the way, and the output says how many values changed.
4. Start the commander with the same `-data` and `-database-url-file`. Keep `panel.db` as a backup; it is no longer
used.

## Backup and restore

**SQLite.** The file is in WAL mode: do not copy it while the commander runs. Stop it, or make a consistent copy with
`(umask 077; sqlite3 <data>/panel.db ".backup backup.db")`. The `umask` keeps the copy readable by you alone; it holds
the player data in plain text. Restore by putting the file back (with its key files) and starting.
The commander itself writes `panel.db.pre-rbac` once, before the one-way migration 2.

**PostgreSQL.** `pg_dump -Fc -f rcon.dump rcon` and `pg_restore -d rcon_new rcon.dump` (a running commander is fine;
the dump is consistent). Restore into an empty database, then start one commander. Always back up the key files from
the data directory with it; a restored database with other key files is refused at start (above).

## Recovery commands

They act on the configured database (SQLite in `-data`, or PostgreSQL by URL) and never start a new install.
`-reset-password`, `-reset-two-factor`, `-enable-local-login`, `-repair-config-state` and `-confirm-config-names` work with the commander stopped or running. **`-restore-admin` needs a
restart of the commander afterwards**: a running commander holds the bindings in memory and does not see the change
(the command says so):

| Command | What it does |
|---|---|
| `-reset-password NAME` | makes a one-time link (7 days) with which the local user chooses a new password; the old password stops working at once (it is replaced by one nobody knows), a passkey no longer logs in on its own, and the sessions and API tokens end. A second factor stays: if somebody else had access to the account, run `-reset-two-factor` as well. Run it again when the link is lost: the new link replaces the old one |
| `-reset-two-factor NAME` | removes every second factor of the user and ends its sessions and API tokens |
| `-restore-admin` | gives the local account `admin` its Super admin binding (scope all) back and enables the account |
| `-enable-local-login` | switches password login back on |
| `-repair-config-state` | writes what the commander remembers about the configuration file (the settings `config_owned_settings`, `config_server_pins`, `config_role_pins`, `config_lost_pins`) anew where it cannot be read, keeps what can be read of it, and prints what it was. Reload the file afterwards ([config.md](config.md#problem-codes)) |
| `-confirm-config-names NAME...` | after that: ties names of the file (`role:NAME`, `server:NAME`) to what has them now |

A damaged value never stops the start. The log names it and what to do; until then the careful side holds:

| Damaged | Until it is written anew |
|---|---|
| the built-in roles that require two factors (setting `builtin_require_2fa`) | all of them do, and the UI shows it; switch it off for one of them, and on again if it should stay. Meanwhile the API tokens of owners without a second factor do not work, and those owners have to set one up at their next login |
| permissions of a role, scope of a binding | the role grants nothing, the binding applies nowhere |
| tags of a ban or a server | those that can be read count, the rest is lost |
| what belongs to the configuration file (above) | the file is refused, what was applied last keeps running, and the UI does not change the settings the file can own |

Both reset commands write audit rows as "command line", and the tokens they end lose their bindings.
(`-restore-admin` and `-enable-local-login` replace the `sqlite3` lines of earlier versions.)

## When the database does not answer

A network database fails now and then. The commander never reads a failure as "no": a login whose second factor
cannot be looked up is refused, a session that cannot be checked is not accepted, the first-run setup stays closed,
and `local_login_off`, the lockout rule and the ban of a player never default to the permissive side. The API answers
**503 `internal`** (the UI shows its message for `internal` and does not log the person out; only `401 unauthorized`
does). An attempt that met a failed lookup is not counted as a login attempt.

What keeps working: roles, bindings, bans, providers and group grants are held in memory, so **bans are enforced and
players kicked** without the database, and a person who is logged in keeps their rights. Enforcing never waits for
it: a join is checked against the bans first and written to the history afterwards, through a queue of 4096 events,
in order with the leaves and with the closing of the sessions of players who are gone. While the database is away the
writer keeps the event it is at and waits; the queue behind it stays bounded, and what does not fit is dropped and
counted, with one line in the log when the database works again; the closing of absent sessions is asked for again
by the next player list instead. A join whose answer was lost is looked for before it is written again. A kick is
counted for its ban once the history could say when the visit began; the kick itself does not wait. At a shutdown the queue is written for 10 s at most
and the ban hit counters that wait for 5 s at most. What needs the database: creating or lifting a ban,
changing roles, users or settings, logging in, queueing or cancelling a restart or update "when empty" and starting
one that a person queued (it waits until the database answers, so that it cannot run twice), and the history (the moderation log lines of a batch the database
did not take are lost and logged; the next ones are written when it answers). After a write whose outcome is unknown
(the connection broke before the answer), the roles and bindings in memory are marked stale: a removal is treated as
done at once, writes that could grant access wait (503), and the commander reads them again until that works. Audit
entries that could not be written are kept (up to 1000) and written when the database answers again; each is also
logged in full. A row whose data the database refuses for good (SQLSTATE class 22 or 23, on SQLite a constraint) is
logged and dropped, so it cannot block the ones behind it; any other failure (a full or read-only database, a
failover, a deadlock) keeps the row.

A stop during the clean-up of old identifiers ends it after the batch it is at and writes its audit entry. The program
waits for that for 20 s at most, while the other steps of the stop run.

Text from players is cleaned once, where a game log line or the player list is read (NUL removed, invalid UTF-8
replaced), so the list, the log, the history and the bans see the same name and the same identifiers; bans made
before that are compared in their cleaned form. A login name, a search text or an audit filter that holds such
characters finds nothing, and the database is not asked: it is an unknown name, counted like one.

A search of the history finds a name by what can be seen of it. The name is stored as it is and there is no second
column: a search for ASCII text reads the visits once more to pick those with something else than visible ASCII in them.
Over 500,000 visits (SQLite, NVMe disk, `BenchmarkSearchLargeHistory`) a search takes about 0.55 s instead of 0.34 s, with
a letter outside ASCII in every name 0.7 to 0.9 s, and 1.4 s for two letters that stand apart in most of these names.

## Known differences

- **Names.** Login names, role names, provider names and server names are unique without regard to case. SQLite folds
  ASCII letters only; the PostgreSQL collation also treats invisible characters (U+2063) and full-width letters as
  equal, so `ａｄｍｉｎ` is "taken" next to `admin`. A login by such a spelling is never taken for the account: after
  the lookup the commander compares the names the way SQLite does, so the throttle counts the name that was typed.
- Accounts created in the same second are in insertion order on SQLite and in id order on PostgreSQL (this matters
  only for the choice of the break-glass account of an install from before it was kept).
- `-race` and the test suite on PostgreSQL need a database whose user may create schemas.
