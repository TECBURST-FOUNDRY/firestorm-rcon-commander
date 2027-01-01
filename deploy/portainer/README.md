<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Portainer

Two stacks, each one file you paste into Portainer's web editor. Nothing has to exist on the host: no folders, no
files, no secrets files. Portainer must manage a Docker host (a standalone environment, not Swarm).

| Stack | What it runs | For |
|---|---|---|
| [`compose.server.yaml`](compose.server.yaml) | commander, PostgreSQL, Caddy with HTTPS | a community or company that stays online |
| [`compose.simple.yaml`](compose.simple.yaml) | one container, SQLite, plain HTTP | a home server, a first try |

The background (what the pieces are, backup, single sign-on, the checklist) is in [../../docs/server-setup.md](../../docs/server-setup.md).

## The server stack

Before you start: a name such as `rcon.example.org` whose DNS record points at the host, and ports 80 and 443 free and
reachable from the internet (Let's Encrypt checks them).

1. **Make the values.** Any password generator works; on a terminal:
   `openssl rand -hex 24` (for `POSTGRES_PASSWORD`) and `openssl rand -hex 12` (for `PANEL_SETUP_CODE`).
   `POSTGRES_PASSWORD` must be letters and digits only (it becomes part of the database address); `PANEL_SETUP_CODE`
   needs at least 16 letters and digits.
2. In Portainer: your environment, **Stacks > Add stack**. Name: `rcon-commander`. Build method: **Web editor**.
3. Paste the whole of [`compose.server.yaml`](compose.server.yaml).
4. Under **Environment variables** add (**Add an environment variable**, or **Advanced mode** and paste three lines):

   | Name | Value |
   |---|---|
   | `DOMAIN` | `rcon.example.org` |
   | `POSTGRES_PASSWORD` | the first value |
   | `PANEL_SETUP_CODE` | the second value |

   Optional: `RCON_COMMANDER_VERSION` (pin a release, for example `0.4.0`), `BIND_ADDRESS` (an address instead of
   every address), `EDGE_PREFIX` (when `10.190.77.0/24` collides with a network you use).
5. **Deploy the stack.** The first start downloads three images and waits for PostgreSQL to be healthy.
6. Open `https://rcon.example.org`, enter the setup code and make the first account. The code is dead after that; you
   leave the variable as it is: nothing reads it any more.

The variables are visible to everybody who may edit the stack in Portainer, and the commander's environment shows
them in `docker inspect`. If that matters, use the Compose version of the stack ([../compose](../compose)), which keeps
the secrets in files.

## The simple stack

1. **Stacks > Add stack**, web editor, paste [`compose.simple.yaml`](compose.simple.yaml).
2. Variable `PANEL_SETUP_CODE` (16 or more letters and digits). To reach it from another computer also set
   `BIND_ADDRESS=0.0.0.0` and `ALLOWED_HOSTS` to the address you will type, for example
   `localhost,127.0.0.1,192.168.1.20`. The connection is plain HTTP: keep it on your home network.
3. **Deploy.** Open `http://<address>:8780` and set up the first account.

## Backup and restore

The database and the data volume (the key files for second-factor secrets, provider secrets and RCON passwords) belong together: back up both
(why: [server-setup.md](../../docs/server-setup.md#backup-and-restore)). On the host, with the stack named
`rcon-commander` (Portainer's *Containers* list shows the names; they are `<stack>-<service>-1`):

```sh
docker exec rcon-commander-postgres-1 pg_dump -U rcon -Fc rcon > rcon.dump
docker run --rm -e OWNER="$(id -u):$(id -g)" --volumes-from rcon-commander-commander-1:ro -v "$PWD:/backup" public.ecr.aws/docker/library/busybox:1.37.0-musl sh -c 'umask 077 && tar czf /backup/data.tgz -C /data . && chown "$OWNER" /backup/data.tgz'
```

Restore into a new stack (deploy it as above), after you **stop the container** `rcon-commander-commander-1` in
Portainer. The commander made its tables when it started, so the database is emptied first:

```sh
docker exec rcon-commander-postgres-1 psql -U rcon -d postgres -c 'DROP DATABASE rcon' -c 'CREATE DATABASE rcon OWNER rcon'
```

```sh
docker run --rm --volumes-from rcon-commander-commander-1 -v "$PWD:/backup:ro" public.ecr.aws/docker/library/busybox:1.37.0-musl sh -c 'tar xzf /backup/data.tgz -C /data && chown -R 65532:65532 /data'
docker exec -i rcon-commander-postgres-1 pg_restore -U rcon -d rcon --no-owner --exit-on-error < rcon.dump
```

Then start the commander container again. For the simple stack stop the container and copy the volume
`<stack name>_data`.

## Update

Open the stack, **Editor**. For a new version change `RCON_COMMANDER_VERSION` in **Environment variables** (or leave
`latest`), then **Update the stack** with **Re-pull image and redeploy** switched on. Back up first. When the
stack file itself changed in a new release, paste the new file in the editor over the old one: your variables stay.
