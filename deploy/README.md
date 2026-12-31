<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<!-- Copyright (C) 2026 TECBURST and contributors -->
# Running the RCON Commander in a container

**A server with PostgreSQL, HTTPS and single sign-on: [docs/server-setup.md](../docs/server-setup.md)** (Compose,
Portainer, Kubernetes, backup and restore, update, monitoring). This page is the small version: one container with
SQLite, and the facts that hold for every way of running the image.

| | |
|---|---|
| Image | `ghcr.io/tecburst-foundry/rcon-commander` (`linux/amd64`, `linux/arm64`) |
| Tags | `<version>` and `<major>.<minor>` per release, `latest` (newest release), `dev` (newest `dev`), `<full commit sha>` (every `dev` push) |
| Base | `gcr.io/distroless/static-debian13:nonroot`: no shell, no package manager, CA certificates included |
| User | `65532:65532`, nothing needs root |
| Port | `8780` (`PANEL_LISTEN=0.0.0.0:8780` inside the image) |
| Data | `/data` (`PANEL_DATA`): `panel.db` (SQLite, WAL, unless PostgreSQL is configured), the key files, `config.yaml` |

The package is private until the owner makes it public. Log in first (`docker login ghcr.io` with a token that has
`read:packages`), or in Kubernetes create the `ghcr-pull` secret.

## What is where

| | |
|---|---|
| [`compose/compose.yaml`](compose/compose.yaml) | one container, SQLite, the first admin password from a file |
| [`compose/compose.server.yaml`](compose/compose.server.yaml) | commander + PostgreSQL + Caddy (HTTPS): [server-setup.md](../docs/server-setup.md) |
| [`compose/compose.external-proxy.yaml`](compose/compose.external-proxy.yaml), [`nginx/`](nginx/rcon-commander.conf) | the same behind your own Traefik or nginx |
| [`portainer/`](portainer/README.md) | stacks to paste into Portainer's web editor |
| [`kubernetes/`](kubernetes/kustomization.yaml) | kustomize base (SQLite) and overlays `postgres`, `postgres-cnpg` |
| [`wine-update/`](wine-update/firestorm-wine-update) | not for a container: the update command for a game server under Wine on the same Linux machine: [wine-update.md](../docs/wine-update.md) |
| [`config.example.yaml`](config.example.yaml) | roles and login providers as code ([config.md](../docs/config.md)) |
| [`podman/`](podman/rcon-commander.container), [`systemd/`](systemd/rcon-commander.service) | Quadlet and a user service |

## Runtime `none`

The `systemd` runtime driver controls a unit on the host; it cannot work in a container. Add servers with runtime
`none`: the panel reads state and moderates over RCON, but start, stop, restart and update commands are not available
(`runtime_unavailable`). The game servers can run anywhere, as long as the commander reaches their RCON TCP port.

## Configuration

Flags and their `PANEL_*` variables are in [options.md](../docs/options.md) and `-help`. In a container use the
variables.

| Variable | Set it when |
|---|---|
| `PANEL_ALLOWED_HOSTS` | the panel is reached under another name than `localhost`/`127.0.0.1` (a reverse proxy, a LAN address). The list **replaces** the default, so keep `localhost,127.0.0.1` in it. A wrong host answers `403 {"reason":"host"}`, health checks included. |
| `PANEL_PUBLIC_URL` | people reach it at `https://name`, and for login with Authentik, Discord or any OIDC provider. Its host is added to the allowed hosts. |
| `PANEL_TRUSTED_PROXY` | a reverse proxy sits in front: its address or CIDR, nothing wider. Without it every client looks like the proxy and the login limit locks everybody out together. |
| `PANEL_DATABASE_URL_FILE` | PostgreSQL instead of SQLite ([database.md](../docs/database.md)) |
| `PANEL_SETUP_CODE_FILE` / `PANEL_SETUP_CODE` | you choose the setup code (16 or more letters and digits) instead of a generated one; used while no account exists, never stored |
| `PANEL_CONFIG` | a configuration file (roles, providers, bindings) |
| `PANEL_MANIFEST_URL` | the game version manifest lives elsewhere |
| `PANEL_SEED_SERVER` | a first server should exist on a fresh install (`name=Home,host=gs.example.com,rconPort=7777,passwordFile=/run/secrets/rcon`) |
| `PANEL_PASSWORD_DIR` | the API may take RCON passwords from files in this directory (mount it read-only) |

The container needs no writable path except `/data`: run it with a read-only root file system, `--cap-drop=ALL` and
`no-new-privileges` (the examples do).

The image checks its own health: `HEALTHCHECK` runs `/rcon-commander -healthcheck`, which asks `/api/health` on the
address in `PANEL_LISTEN` (with a `Host` name from `PANEL_ALLOWED_HOSTS`), so `docker inspect` and `podman ps` show
`healthy`. It sees the `PANEL_*` variables but not flags passed as arguments of the container: change the listen
address or the allowed hosts with the variables. Images older than this check do not know the flag: with a pinned older
`RCON_COMMANDER_VERSION`, remove the `healthcheck` (Quadlet: `Health*`) lines of the example. Kubernetes probes
`/api/health` itself and the server stack also checks it through Caddy. By hand:
`curl -s http://127.0.0.1:8780/api/health`. The health answer does not check the database.

## The data volume

Use a named volume: the image ships `/data` owned by `65532`, and Docker and Podman copy that ownership into a new
named volume. A bind mount must be owned by `65532` already (`chown 65532:65532 ./data && chmod 700 ./data`; rootless Podman: add `:U` to
the mount). In Kubernetes `fsGroup: 65532` does it.

One commander per database: never run two containers on one volume (SQLite has one writer), never scale the
Deployment above one replica (on PostgreSQL the second refuses to start).

## First account

Without settings the panel writes a one-time setup code to `/data/setup-code`; the web UI asks for it on the first
visit (code, username, password; the first account becomes Super admin and the file is deleted). The image has no
shell, but `docker cp` reads the file:

```sh
docker cp rcon-commander:/data/setup-code - | tar -xO     # or: podman cp ...
```

Better for a server nobody should have to read a file on: choose the code (`PANEL_SETUP_CODE_FILE`), or give the first
admin password from a file (`PANEL_INITIAL_ADMIN_PASSWORD_FILE`, user `admin`, 12 to 72 bytes; read only on a fresh
install, which the Compose and Kubernetes base files do).

## Docker, Podman, Quadlet

```sh
docker run -d --name rcon-commander --restart unless-stopped \
  -p 127.0.0.1:8780:8780 -v rcon-commander-data:/data \
  --read-only --cap-drop=ALL --security-opt no-new-privileges \
  ghcr.io/tecburst-foundry/rcon-commander:latest
```

Podman takes the same command. Publishing on `127.0.0.1` keeps the panel off the network; put a TLS reverse proxy in
front for remote access. **Compose:** [`compose/compose.yaml`](compose/compose.yaml) (steps at the top).
`RCON_COMMANDER_VERSION=0.1.0 docker compose -f deploy/compose/compose.yaml up -d`. **Quadlet:**
[`podman/rcon-commander.container`](podman/rcon-commander.container) (commands at the top; the container is named
`systemd-rcon-commander`).

## Kubernetes, short

`kubectl apply -k deploy/kubernetes` applies the base: Namespace (Pod Security `restricted`), a 1 Gi
PersistentVolumeClaim, one replica with `Recreate`, probes on `/api/health`, the admin-password Secret, a Service and
a NetworkPolicy (ingress 8780; egress DNS, TCP 7777 for RCON, TCP 443). Create the namespace, the Secret
`rcon-commander-admin` (`initial-admin-password`) and the pull secret first, as in
[server-setup.md](../docs/server-setup.md#kubernetes). Set `newTag` in `kubernetes/base/kustomization.yaml` to a
release or a digest. Add the RCON port of every server (and an `ipBlock`) to the NetworkPolicy; without a CNI that
enforces it, it does nothing. An idle panel without servers holds about 25 MB; the 256 Mi limit is a start for a large
fleet.

## Upgrades and backup

The panel migrates its database when it starts, so an upgrade is a new image under the same volume. Back up first; a
downgrade across a schema change is not supported. A push to `dev` that changes the program publishes `:<full sha>`, and so
does every release commit; a release adds the version tags without a rebuild, so its image is the one that was tested
and scanned.

SQLite: copy the data volume **while the commander is stopped** (WAL mode):

```sh
docker stop rcon-commander
docker run --rm -v rcon-commander-data:/data:ro -v "$PWD":/backup \
  public.ecr.aws/docker/library/busybox:1.37.0-musl sh -c 'umask 077 && tar czf /backup/rcon-commander-data.tgz -C /data .'
docker start rcon-commander
```

The backup holds the admin password hash and every RCON password, sealed, together with the key files that open them (`server-password-key` and the
others): store it like a secret. A backup made before the RCON passwords were sealed holds them in clear text ([database.md](../docs/database.md#rcon-passwords)). PostgreSQL (database and
data directory together): [server-setup.md](../docs/server-setup.md#backup-and-restore).

## Build it yourself

```sh
docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=dev -t rcon-commander .
```

Both builders (Node for the UI, Go for the binary) run on the build machine and cross-compile, so a multi-arch build
needs no emulation. `make deploy-check` lints the Dockerfile and validates the Kubernetes files, the Compose and
Portainer files and the example configuration; `make stack-test` and `make k8s-test` run them for real (they need
Docker; CI runs each when its files change, and both before a release).
