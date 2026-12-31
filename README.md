<p align="center"><img src="docs/brand/logo.png" alt="Firestorm RCON Commander (FRC)" width="600"></p>

<p align="center">
  <a href="https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/actions/workflows/ci.yml?query=branch%3Amain"><img alt="CI" src="https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="License: AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-blue"></a>
  <img alt="Windows and Linux" src="https://img.shields.io/badge/runs_on-Windows_%7C_Linux_%7C_Docker_%7C_Kubernetes-2f6f4f">
  <img alt="SQLite or PostgreSQL" src="https://img.shields.io/badge/storage-SQLite_or_PostgreSQL-003B57">
  <img alt="14 languages" src="https://img.shields.io/badge/languages-14-f58a00">
</p>

**Run your Firestorm game servers from a web page, on your PC or your phone.** See who plays, read the chat, kick or
ban in two taps, change the map. One server at home or a hundred for a community: it is the same program.

The Firestorm RCON Commander, **FRC** for short, uses RCON, the remote control that every Firestorm server already
has. You install nothing in the game.

| Players on the phone | One tap: what you can do | Ban, on one or all servers | Find a player again |
|---|---|---|---|
| ![Player list on a phone](docs/screenshots/phone-dark.png) | ![Actions for a player](docs/screenshots/phone-actions.png) | ![Ban dialog](docs/screenshots/phone-ban-dialog.png) | ![Player search](docs/screenshots/phone-find.png) |

On a PC (1920 x 1080), all servers in one list:

![Server list on the desktop, light](docs/screenshots/desktop-light.png)

One server, with everybody who plays on it:

![Players of a server on the desktop, dark](docs/screenshots/desktop-dark.png)

<sub>Made-up servers and players.</sub>

## Which way is yours?

| | **At home** | **On a server** |
|---|---|---|
| For | you run a game server on your PC and want to manage it | you run servers for a community or a company, with a team |
| You need | to unzip a file and double-click a program | Docker, Portainer or Kubernetes, and a domain name |
| Database | none to set up, it is one file | PostgreSQL (or the same file) |
| Login | username and password | also Discord, Authentik, Keycloak or any OpenID Connect provider |
| Guide | **[Getting started at home](docs/getting-started.md)** | **[Server setup](docs/server-setup.md)** |

You can start at home and move to a server later: one command copies your data
([how](docs/database.md#moving-from-sqlite-to-postgresql)).

### At home, in five steps

1. Download the file for your computer from the [releases page](https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/releases/latest):
   `windows_amd64.zip` for Windows, `linux_amd64.tar.gz` for Linux.
2. Unzip it into a folder that can stay there.
3. Double-click `rcon-commander.exe` (Linux: `./rcon-commander`). Your browser opens. Leave the black window open.
4. Choose a username and a password.
5. Press **Add server** and enter the RCON port and the RCON password of your game server. The form tells you in which
   file they are.

Stuck, or want it on your phone, too? The [guide](docs/getting-started.md) goes through every step, with the warning
Windows shows on the first start.

### On a server

The commander behind HTTPS with PostgreSQL, and only the proxy reachable from outside:

| You use | Start here |
|---|---|
| Docker Compose, with Caddy, Traefik or nginx | [Server setup: Compose](docs/server-setup.md#compose) |
| Portainer | [one stack to paste](deploy/portainer/README.md) |
| Kubernetes | [kustomize base and overlays](docs/server-setup.md#kubernetes), with your PostgreSQL or CloudNativePG |
| Docker or Podman, one container and no database server | [the small setup](deploy/README.md) |

Then, as you need it:

- **Login with Discord, Authentik, Keycloak and others:** [step by step for each](docs/login-providers/README.md).
  A Discord role is linked by its ID, never by its name.
- **Roles, providers and tags in a file** that lives in Git: [configuration as code](docs/config.md).
- **Backup, update, monitoring:** [server setup](docs/server-setup.md#backup-and-restore).
- **Every command line option:** [options](docs/options.md).

## What it can do

- **All servers on one page,** with map, players and state. Still fast with more than a hundred.
- **Moderate:** kick, ban, mute, warn, send a message, move to the other team. If you like, all your servers read who was
  removed and why.
- **Bans that hold.** They recognise the player, not only the name, and count on one server, some or all of them.
- **History and search:** who was on which server and when. Ban someone who has already left.
- **Several names, one PC:** see at a glance who plays under more than one name, by hardware ID, also in the player list.
- **Live chat and log,** a console with suggestions, map change, end of the round.
- **Updates:** see which game servers run an old version. On Linux the commander can also start, stop and update them
  ([update command for a server under Wine](docs/wine-update.md)).
- **A team with roles:** who may do what, on which servers. Every action is in a log.
- **Private mode** hides IP addresses and player IDs with one tap, for streams and screenshots.
- **Phone first:** can be added to the home screen, light and dark, 14 languages, Arabic from right to left.

## Safe to use?

- **At home** the commander answers only on your own PC until you start it with phone access. Never open its port in
  your router: for access from outside you need HTTPS, see [server setup](docs/server-setup.md).
- **RCON is not encrypted.** Whoever can listen between commander and game server can read its password. Keep both on
  the same machine or network, or let only the commander's address through the firewall.
- **Accounts:** two-factor login with an app or passkeys, roles that can require it, limits on wrong passwords.
- **Player data:** the commander stores IP addresses and player IDs, because bans need them.
  [What is stored, for how long, and how to delete it](docs/player-data.md).
- **Found a security problem?** Please do not open a public issue: [SECURITY.md](SECURITY.md).

## Build it yourself, take part

You need Go 1.27 and Node.js 26.

```sh
make build               # the program with the web page inside: bin/rcon-commander
make dev                 # for development: the program and the web page with live reload
npm --prefix web run dev:mock   # only the web page, with made-up servers
make test
```

[How to contribute](CONTRIBUTING.md) · [Design](docs/design.md) · [API](docs/api.md) · [Working rules](AGENTS.md)

## License

[GNU AGPL-3.0](LICENSE) (`AGPL-3.0-only`). Copyright (C) 2026 TECBURST and contributors. You may use, change and pass
it on. If you run a changed version for other people over a network, you must offer them its source code.

This is a community project, not an official Totem Arts product. Firestorm and its assets belong to Totem Arts.
