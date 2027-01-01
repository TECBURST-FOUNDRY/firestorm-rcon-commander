<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Server setup

For you if you run servers for a community or a company, know Docker or Kubernetes, and want a commander that can be
left running: PostgreSQL, HTTPS, single sign-on, backups, updates. For a PC at home see
[getting-started.md](getting-started.md).

## What you get

```text
 browser ──HTTPS──▶ Caddy (80, 443) ──▶ commander (8780) ──▶ PostgreSQL
                    certificates          web UI, API          bans, roles, history
                    from Let's Encrypt    key files in /data   (not reachable from outside)
                                              │
                                              └──RCON──▶ your game servers
 login with Authentik or Discord: browser ◀─▶ provider ◀─▶ commander
```

- Only the proxy is reachable from outside. The database sits on a network that has no way in and no way out.
- Everything secret is a file (Compose, Kubernetes) or a variable you set once (Portainer).
- The commander is **one process**. It holds logins, bans in force and open live streams in memory, and takes a lock
  on the database, so it is never scaled to two. A restart takes seconds; an outage of the database does not stop it
  (see "Monitoring").

## Which way fits whom

| You run | Use | Files |
|---|---|---|
| one machine with Docker | **Compose** with Caddy | [`deploy/compose/compose.server.yaml`](../deploy/compose/compose.server.yaml) |
| the same, with Traefik or nginx already on it | Compose without Caddy | [`compose.external-proxy.yaml`](../deploy/compose/compose.external-proxy.yaml), [`nginx/rcon-commander.conf`](../deploy/nginx/rcon-commander.conf) |
| Portainer | **one pasted stack**, nothing on the host | [`deploy/portainer/`](../deploy/portainer/README.md) |
| Kubernetes | **kustomize** overlay, your own or CloudNativePG PostgreSQL | [`deploy/kubernetes/`](../deploy/kubernetes) |
| one machine, no database server wanted | the small file with SQLite | [`deploy/README.md`](../deploy/README.md) |

PostgreSQL is the choice for a server that stays up: its backup tools, its own host or cluster, and a data
directory that is disposable. SQLite is fine for one host; [database.md](database.md) lists the differences.

## Compose

You need a machine with Docker Compose 2.24 or later, a name (say `rcon.example.org`) whose DNS record points at it,
and ports 80 and 443 free and reachable (Let's Encrypt asks for them).

1. Copy `deploy/compose/compose.server.yaml` and `deploy/compose/.env.example` into a folder. Then
   `cp .env.example .env` and set `DOMAIN`. Every value in the file has a line that says what it does; pin
   `RCON_COMMANDER_VERSION` to a release.
2. Make the secrets: three files, readable by the containers, closed to everybody else:

<!-- stacktest: secrets -->
```sh
mkdir -m 700 secrets
db=$(openssl rand -hex 24)
printf %s "$db" > secrets/postgres-password
printf 'postgres://rcon:%s@postgres:5432/rcon?sslmode=disable' "$db" > secrets/database-url
printf %s "$(openssl rand -hex 12)" > secrets/setup-code
unset db
chmod 444 secrets/*   # the containers run as other users and must read them; the folder (700) keeps everybody else out
```

3. `docker compose up -d`. PostgreSQL starts first and must be healthy; the commander waits for it by itself as well.
4. Open `https://rcon.example.org`, enter the setup code (`cat secrets/setup-code`) and make the first account
   (see "First administrator").

What the file sets, so you do not have to:

- **Networks:** `edge` (proxy and commander, with a way out for game servers and login providers) and `db`
  (commander and PostgreSQL, `internal`). Only Caddy publishes ports.
- **Names and addresses:** `PANEL_PUBLIC_URL` (the address login providers send people back to), `PANEL_ALLOWED_HOSTS`
  (your name, plus `localhost` for the proxy's health check) and `PANEL_TRUSTED_PROXY` (exactly the proxy's fixed
  address on `edge`: only it is believed about the client's address, so the login limit counts per person and not all
  together).
- **Live streams:** Caddy does not buffer or time out `/api/events`.
- **Hardening:** read-only root file systems, all capabilities dropped (Caddy keeps `NET_BIND_SERVICE`),
  `no-new-privileges`, memory and process limits, rotated logs (10 MB, 5 files), `stop_grace_period: 60s`.
- **Data:** the volume `data` holds the key files (`mfa-secret-key`, `provider-secret-key`, `server-password-key`,
  `identifier-key`) and `caddy_data` the certificates. Keep both.

**Your own Traefik or nginx.** In `.env` set `COMPOSE_FILE=compose.server.yaml:compose.external-proxy.yaml` and
`PROXY_TRUSTED` (the proxy's address as the commander sees it). The override turns Caddy off, joins the commander to
Traefik's network with labels, and publishes `127.0.0.1:8780` for nginx. The nginx server block is
[`deploy/nginx/rcon-commander.conf`](../deploy/nginx/rcon-commander.conf): `X-Forwarded-For` set to `$remote_addr`, no
buffering, a long read timeout.

## Portainer

Paste one file into the web editor and fill in three variables: [deploy/portainer/README.md](../deploy/portainer/README.md)
has the clicks, how to make the values and how to update. A simple stack (SQLite, one container) is there too.

## Kubernetes

The base in [`deploy/kubernetes/base`](../deploy/kubernetes/base) runs on SQLite (`kubectl apply -k deploy/kubernetes`).
For PostgreSQL use an overlay:

```sh
kubectl apply -f deploy/kubernetes/base/namespace.yaml        # Pod Security "restricted"
# the admin password (12 to 72 bytes), the database URL: typed without echo, never in shell history or git
read -rsp 'Admin password: ' pw; echo
printf %s "$pw" | kubectl -n rcon-commander create secret generic rcon-commander-admin --from-file=initial-admin-password=/dev/stdin; unset pw
kubectl -n rcon-commander create secret docker-registry ghcr-pull --docker-server=ghcr.io --docker-username=<user> --docker-password=<token with read:packages>
```

- **Your own PostgreSQL** (a managed service, a server): make the database and user
  ([database.md](database.md#setting-the-database-up)), create the Secret `rcon-commander-database` with the key
  `url` (shape: [`examples/database-secret.yaml`](../deploy/kubernetes/examples/database-secret.yaml)), then
  `kubectl apply -k deploy/kubernetes/overlays/postgres`. The overlay mounts the URL as a file
  (`PANEL_DATABASE_URL_FILE`), and adds egress to TCP 5432 to the NetworkPolicy; narrow that to your database.
- **CloudNativePG** (the operator installed): `kubectl apply -k deploy/kubernetes/overlays/postgres-cnpg`. It adds a
  `Cluster` named `rcon-pg` (database and owner `rcon`) and reads the URL from the Secret the operator makes
  (`rcon-pg-app`, key `uri`): nothing to create, no password passes through you. Size, storage class and backups of
  the cluster are yours to set in `cluster.yaml`.
- **Sealed or external secrets:** keep the two Secrets out of git in the shape of the examples: seal them with
  `kubeseal`, or let External Secrets write `rcon-commander-database`
  (key `url`) from your vault. The commander reads the files at start; after a rotation restart the pod
  (`kubectl -n rcon-commander rollout restart deploy/rcon-commander`).
- **Why one replica:** `replicas: 1` stays, with `strategy: Recreate`. Logins, bans in force and open streams live in
  memory, and one commander takes the lock on the database; a second pod would either be refused or hold a state the
  first cannot see. The PersistentVolumeClaim stays too: the key files live on it, also with PostgreSQL.
  `terminationGracePeriodSeconds: 60` lets a commander on a hanging database stop (up to 45 s).
- **Ingress:** [`examples/ingress.yaml`](../deploy/kubernetes/examples/ingress.yaml) has TLS and the settings for the
  live streams (no buffering, long timeout). Set `PANEL_PUBLIC_URL`, `PANEL_ALLOWED_HOSTS` and `PANEL_TRUSTED_PROXY` on
  the Deployment to match (a patch in your own overlay).
- Pod Security `restricted` holds: non-root 65532, read-only root, no capabilities, `RuntimeDefault` seccomp.

## First administrator

The first visit asks for the **setup code** (`PANEL_SETUP_CODE_FILE`, a file you made; at least 16 characters, 8 of
them different; best a generated one such as `openssl rand -hex 12`; never stored; dead after the first account).
Choose a name and a password of at least 12 characters: the account becomes
Super admin on all servers. In Kubernetes the base takes the first password from the Secret
`rcon-commander-admin` instead (user `admin`).

**Keep one local account as the way back in.** The break-glass `admin` works with a password even when password login
is switched off and every provider is down; without it an outage at Authentik or Discord locks you out. Do not give
it away to a provider group and do not remove its Super admin binding. If that happened, stop the commander and run
`docker compose run --rm commander -restore-admin`, then start it again (Kubernetes: a `kubectl run` of the image
with the same arguments and the Secret; `-restore-admin` needs a restart of the commander afterwards).

**Two-factor for local admins.** Open *Account > Security*, enrol an authenticator app (or a passkey) and keep the
recovery codes. A role can require it (`requireTwoFactor: true` in the configuration file, or in the UI): its holders
are asked to enrol at the next login. People who sign in through Authentik or Discord are not asked here: turn
two-factor on at the provider. If a local admin loses the authenticator and the recovery codes:
`docker compose run --rm commander -reset-two-factor NAME`.

## Single sign-on

| | Authentik (or Keycloak, Entra, Google) | Discord |
|---|---|---|
| For | a company, or a community that runs its own identity system | a gaming community that already lives on Discord |
| People | accounts you manage; groups, two-factor and offboarding are yours | everybody on your Discord server |
| Roles from | groups the provider sends (`groupClaim`) | Discord roles of your server |
| Guide | [authentik.md](login-providers/authentik.md) | [discord.md](login-providers/discord.md) |

Both need `PANEL_PUBLIC_URL` (already set by the files above) and a redirect address registered at the provider:
`https://rcon.example.org/api/auth/callback/<provider id>`. Nobody gets access by default: a new person waits until a
binding for one of their groups applies. Overview and rules: [login-providers/README.md](login-providers/README.md).

**Roles as code.** [`deploy/config.example.yaml`](../deploy/config.example.yaml) is a commented configuration file with
a custom role, an Authentik provider, a Discord provider and bindings from an Authentik group and from a Discord role
(Super admin can never be bound to a group). Copy it, change the names, put the client secrets into files next to it
(`secrets/authentik.secret`), check it with `rcon-commander -check-config FILE` and start with `PANEL_CONFIG`. In
Compose add a read-only mount of the folder and the variable in a `compose.override.yaml`. Fields and rules:
[config.md](config.md).

## Backup and restore

**The database and the data directory belong together.** The database holds the accounts, bans, roles and history,
and the sealed values in it (second-factor secrets, provider client secrets, RCON passwords) can only be read with the key files in
the data directory. A database backup without the key files cannot be used fully, and the commander refuses to start
on it; the key files without the database are an empty install. Back up both, at the same time, and keep them like
secrets.

<!-- stacktest: backup -->
```sh
(umask 077; mkdir -p backup)
docker compose exec -T postgres pg_dump -U rcon -Fc rcon > backup/rcon.dump
docker run --rm -e OWNER="$(id -u):$(id -g)" --volumes-from "$(docker compose ps -aq commander)":ro -v "$PWD/backup:/backup" public.ecr.aws/docker/library/busybox:1.37.0-musl@sha256:ab3c17bffe320906cb217e1ef8d840a2c188a4a133b53216f6f10acb6360981d sh -c 'umask 077 && tar czf /backup/data.tgz -C /data . && chown "$OWNER" /backup/data.tgz'
```

The dump is consistent while the commander runs. Run it from a schedule (cron, a systemd timer) and copy `backup/` off
the machine. Restore into a **new, empty** stack made as in "Compose" (own secrets, same `.env`; use the same `DOMAIN`
and image version or newer), in the same folder layout, with `backup/` next to the compose file:

<!-- stacktest: restore -->
```sh
docker compose create commander
docker run --rm --volumes-from "$(docker compose ps -aq commander)" -v "$PWD/backup:/backup:ro" public.ecr.aws/docker/library/busybox:1.37.0-musl@sha256:ab3c17bffe320906cb217e1ef8d840a2c188a4a133b53216f6f10acb6360981d sh -c 'tar xzf /backup/data.tgz -C /data && chown -R 65532:65532 /data'
docker compose up -d --wait postgres
docker compose exec -T postgres pg_restore -U rcon -d rcon --no-owner --exit-on-error < backup/rcon.dump
docker compose up -d
```

Never restore into a database a commander is using: stop it first. If you restore the database without the data
directory the commander says so and does not start:

```text
the key file server-password-key is missing from the data directory: the database holds values sealed with another key.
Restore server-password-key from your backup into the data directory ...
```

(`-accept-new-keys` starts anyway and loses the second-factor secrets, provider secrets and RCON passwords; use it only when the data
directory is really gone.) Kubernetes: `kubectl exec` into the database pod for `pg_dump`/`pg_restore`, or the backup
of CloudNativePG; copy the key files out of the volume with a pod that mounts the claim (the image has no shell). Try
a restore before you need it.

## Update and going back

1. Back up (above).
2. Set the new tag in `.env` (`RCON_COMMANDER_VERSION=0.4.0`), `docker compose pull`, `docker compose up -d`.
   Kubernetes: change `newTag` in `base/kustomization.yaml` and apply the overlay again. Portainer: change the variable
   and *Update the stack*, with *Re-pull image*.
3. The commander migrates the database at start. The first version that seals the RCON passwords makes the key file
   `server-password-key` in the data directory then: it belongs in every backup from now on
   ([database.md](database.md#rcon-passwords)). Check `https://<DOMAIN>/api/health` and the log.

Going back to an older version after a release that changed the database is **not supported**: restore the backup
from step 1 into an empty stack running the old version. Without a schema change only the tag moves back.

### A new major version of PostgreSQL

The server stack runs PostgreSQL 19. A stack made with version 0.4.0 or older runs PostgreSQL 18, and its database has to
be moved once. This has nothing to do with the version of the commander, which works with PostgreSQL 15 or later: to
move later, keep the `image:` line of `postgres` in your compose file as it is.

PostgreSQL 19 does not read the files of 18. Started on them it stops with `there appears to be PostgreSQL data in` and
changes nothing; go back to the old `image:` line and everything runs as before.

1. Back up (above). Then, still with the **old** compose file, stop the commander, dump the database and put the old
   files aside (they stay in the volume):

<!-- stacktest: postgres-major-dump -->
```sh
docker compose stop commander &&
(umask 077; mkdir -p backup) &&
docker compose exec -T postgres pg_dump -U rcon -Fc rcon > backup/rcon-18.dump &&
docker compose stop postgres &&
docker run --rm --volumes-from "$(docker compose ps -aq postgres)" public.ecr.aws/docker/library/busybox:1.37.0-musl@sha256:ab3c17bffe320906cb217e1ef8d840a2c188a4a133b53216f6f10acb6360981d mv /var/lib/postgresql/18/docker /var/lib/postgresql/18/kept
```

2. Take the new compose file, or only its `image:` line of `postgres`. Then restore the dump and start everything:

<!-- stacktest: postgres-major-restore -->
```sh
docker compose up -d --wait postgres &&
docker compose exec -T postgres pg_restore -U rcon -d rcon --no-owner --exit-on-error < backup/rcon-18.dump &&
docker compose up -d
```

3. Sign in and look at your servers and bans. When all is well, free the space of the old files:
   `docker compose exec postgres rm -r /var/lib/postgresql/18`. Until then the way back is to stop the stack, rename
   `18/kept` to `18/docker` again with a `docker run` like the one above, and start with the old `image:` line; what was
   changed since the move is lost then.

Portainer: the same steps on the host with `docker stop`, `docker exec -i` and the names of the containers; the new
`image:` line goes into the stack's editor. Kubernetes: the overlay for CloudNativePG stays on PostgreSQL 18 until the
operator's project publishes an image for 19; a database of your own is yours to update.

## Monitoring

- **`GET /api/health`** answers `200 {"ok":true,...}` as long as the commander runs. It does **not** check the
  database (a restart would not bring it back). Use it as the liveness check (Kubernetes
  probes it with `Host: localhost`; the proxy's health check does the same).
  The image asks it itself (`-healthcheck`), so `docker compose ps` shows the commander as healthy.
- **When the database is gone** the commander stays up and waits for it. People who are signed in stay signed in; every
  request that needs the database answers **503 `internal`** (the UI says so and does not log anybody out), bans are
  still enforced and players still kicked, creating bans and logging in are not possible. A database that hangs
  instead of refusing ends a request after 10 s, and all later ones fail at once until it answers (checked every 5 s).
  It recovers by itself within seconds of the database coming back; no restart.
- **Watch** the container health of PostgreSQL (`docker compose ps`), the 5xx rate of the proxy, and the log of the
  commander for `waiting for PostgreSQL`, `lock connection ... was lost` and `lock ... is held again`.
- A commander that cannot start (a key file that does not fit, another commander holding the lock) exits with a
  message and the restart policy tries again: that shows as restarts.

## Checklist before you open it to others

- [ ] `DOMAIN` resolves to this machine, ports 80 and 443 reach it, and `https://<DOMAIN>` shows a valid certificate.
- [ ] Only ports 80 and 443 are published (`docker compose ps`), and the database port is not.
- [ ] The first account exists, uses a long password and has two-factor on; the setup code file is not needed any more.
- [ ] A login provider works (**Test login** in the UI) and a local `admin` with Super admin remains.
- [ ] A person you know got a role through a group, and one without a group sees "No access yet".
- [ ] A **restore** into a second stack worked, from a backup that included `data.tgz`.
- [ ] The backup runs on a schedule and leaves the machine.
- [ ] `RCON_COMMANDER_VERSION` is pinned, and you know how to update and how to go back.
- [ ] Somebody is told when PostgreSQL is unhealthy or the proxy answers 5xx.
