<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Command line options

At home you need none of these: double-click the program, see [getting-started.md](getting-started.md).

`rcon-commander -help` prints the same list. An option with a variable can be set either way; the option wins. In a
container use the variables ([deploy/README.md](../deploy/README.md#configuration)).

## Where it listens and how it is reached

| Option | Variable | What it does |
|---|---|---|
| `-listen` | `PANEL_LISTEN` | Addresses to listen on, separated by commas. Default `127.0.0.1:8790`: only this computer. If one cannot be opened, the start stops. See [lan.md](lan.md) |
| `-lan` | | Listens on this computer and on its home network, and prints the address for the phone. Not together with `-listen` |
| `-public-url` | `PANEL_PUBLIC_URL` | The address people use, `https://name[:port]` (http only for localhost). Needed for passkeys under a name and for login with Discord or OpenID Connect |
| `-allowed-hosts` | `PANEL_ALLOWED_HOSTS` | Host names the commander answers to. Without it: the hosts of `-listen` and this computer. A list of your own replaces that; only the host of `-public-url` is always added. `*` allows any |
| `-trusted-proxy` | `PANEL_TRUSTED_PROXY` | Addresses of your reverse proxy: only these are believed about where a request came from. Nothing wider than the proxy itself |
| `-no-browser` | | Does not open the browser on the first start |

## Data and the first account

| Option | Variable | What it does |
|---|---|---|
| `-data` | `PANEL_DATA` | The data folder. Without it: `./data` if it exists, else `data` next to the program |
| `-database-url-file` | `PANEL_DATABASE_URL_FILE` | Use PostgreSQL: a file with the connection URL. `PANEL_DATABASE_URL` holds the URL itself. See [database.md](database.md) |
| `-setup-code-file` | `PANEL_SETUP_CODE_FILE` | A setup code you choose (16 or more letters and digits, at least 8 different ones) instead of a generated one; the generated one is better (leave the option out). `PANEL_SETUP_CODE` holds the code itself |
| `-initial-admin-password-file` | `PANEL_INITIAL_ADMIN_PASSWORD_FILE` | A file with the first password of the account `admin`, instead of the setup page. See below |
| `-seed-server` | `PANEL_SEED_SERVER` | Adds a first game server if there is none: `name=Home,host=127.0.0.1,rconPort=7777,passwordFile=/path` |
| `-config` | `PANEL_CONFIG` | A configuration file for roles, login providers and tags. See [config.md](config.md) |

**First password from a file.** For containers and services where nobody can open the setup page. The file is read only
while no account exists: at least 12 characters, one line break at the end is removed. If the file is missing, empty or
too short, the start stops, so a broken mount does not go unnoticed. With systemd,
`LoadCredential=initial-admin-password:/etc/rcon-commander/admin-password` is found without the option. The password is
never written to the log.

## Limits for administrators

| Option | Variable | What it does |
|---|---|---|
| `-update-command-dir` | `PANEL_UPDATE_COMMAND_DIR` | An update command set in the web page must be a program in this folder. Set it when not every administrator may run programs on the machine |
| `-password-dir` | `PANEL_PASSWORD_DIR` | RCON passwords may be read from files in this folder. Without it, from none |

## The way back in, and other commands that run once

These do their work and end. The commander may keep running meanwhile, except for `-copy-sqlite-to-postgres`.

| Option | What it does |
|---|---|
| `-reset-password NAME` | Makes a link (works once, for 7 days) with which this person chooses a new password. The old password, login by passkey alone and API tokens stop at once |
| `-reset-two-factor NAME` | Removes the authenticator app, passkeys and recovery codes of this person, signs them out and ends their API tokens |
| `-restore-admin` | Gives the account `admin` all rights back and switches it on |
| `-enable-local-login` | Switches login with a password on again, when no login provider works |
| `-repair-config-state` | Writes what the commander remembers about the configuration file anew where it cannot be read: the way on when the file is refused with `broken_state`. See [config.md](config.md#problem-codes) |
| `-confirm-config-names NAME...` | After `-repair-config-state`: says that names in the configuration file (`role:NAME`, `server:NAME`) mean the roles and servers that have them now. See [config.md](config.md#problem-codes) |
| `-check-config FILE` | Checks a configuration file and says in which line a mistake is |
| `-healthcheck` | Asks `/api/health` of the commander that runs on the `-listen` address: ends with 0 when it answers, else with 1 and one line why. Reads `-listen`, `-lan` and `-allowed-hosts` (and their variables) only. The container image checks itself with it |
| `-copy-sqlite-to-postgres` | Copies the data into an empty PostgreSQL database. Stop the commander first: the copy is refused while it runs. See [database.md](database.md#moving-from-sqlite-to-postgresql) |
| `-version` | Prints the version |

## Rarely needed

| Option | Variable | What it does |
|---|---|---|
| `-accept-new-keys` | | Starts although the key files of the data folder are lost (on SQLite only `server-password-key` is checked). What they protected (second factors, provider secrets, RCON passwords) must be set up again |
| `-source-url` | `PANEL_SOURCE_URL` | Where the source code of this program is offered, shown in the web page. Set it to yours when you run a changed version for others (AGPL, section 13) |
| `-manifest-url` | `PANEL_MANIFEST_URL` | Where the current game version is looked up |
