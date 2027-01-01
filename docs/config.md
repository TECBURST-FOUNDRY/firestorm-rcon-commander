<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Configuration file

Roles, bindings, login providers, server tags and a few settings can be defined as code in one YAML file. The file is
read from disk (`-config FILE` or `PANEL_CONFIG`) or set in the UI (Configuration page, permission `auth.manage`). It is
never fetched from a URL. Editors can use the JSON Schema `docs/config.schema.json` for completion
(`# yaml-language-server: $schema=...`).

**One owner per object.** An object defined in the file is owned by the file: the UI shows "Managed by config file" and the
API answers `409 managed_by_config` to edits. Objects made in the UI stay editable and are never touched by the file.

## Example

```yaml
version: 1
settings:
  localLogin: true               # password login for everyone but the break-glass admin
  identifierRetentionDays: 90    # 0 keeps IP, HWID, UUID and SteamID in history, and the moderation log, forever
roles:
  - name: Event moderator
    permissions: [servers.view, log.view, players.kick, players.mute]
    requireTwoFactor: true
providers:
  - id: keycloak
    kind: oidc
    name: Keycloak
    enabled: true
    issuer: https://sso.example.org/realms/main
    clientId: commander
    clientSecretFile: /run/secrets/keycloak   # or clientSecret: ${KEYCLOAK_SECRET}
    groupClaim: groups
  - id: discord
    kind: discord
    name: Discord
    guildId: "123456789012345678"
    clientId: "987654321098765432"
    clientSecretFile: /run/secrets/discord
bindings:
  - role: Admin
    user: alice
    scope: {kind: all}
  - role: Event moderator
    group: keycloak:event-mods              # provider-id:group
    scope: {kind: tags, tags: [eu]}
  - role: Moderator
    discordRole: "111222333444555666"       # role id of the guild of the Discord provider
    scope: {kind: servers, servers: [EU One]}
serverTags:
  - server: EU One
    tags: [eu, ranked]
```

## Fields

| Field | Meaning |
|---|---|
| `version` | Required, `1`. |
| `settings.localLogin` | Password login on or off. The break-glass account (the original `admin`, or the account of the first-run setup; an install set up earlier under another name than `admin` has none) always works. Refused when no Super admin could log in afterwards. |
| `settings.publicUrl` | `https://host[:port]`, used only when `-public-url` is not set; read at start, a change needs a restart (reported as a warning). **Only a file on disk may set it**: an upload with it is refused (`public_url_upload`). |
| `settings.identifierRetentionDays` | 0 to 3650. A daily job clears IP, HWID, UUID and SteamID of finished history sessions older than this and keeps the rest of the row; bans keep theirs. It also deletes the rows of the moderation log (table `modlog`: chat, joins, admin and panel lines) older than this; that log is written without addresses, hardware ids, UUIDs and SteamIDs, and a line is cut to 2048 bytes. With 0 nothing is deleted. It writes an `identifiers.purge` audit row with the count of rows changed or deleted. |
| `roles[].name`, `permissions`, `requireTwoFactor` | A custom role. `permissions` come from the catalogue (`servers.view` ... `settings.manage`, see the schema); `console.run` needs `players.view_identifiers`. Built-in roles are named in bindings, not defined. |
| `bindings[].role` | Name of a built-in role, a role of the file or a role made in the UI. |
| `bindings[].user` / `group` / `discordRole` | Exactly one. `user` is a user name; **users are not created by the file**: in a file on disk a binding for an unknown user waits, is reported (status and log) and is applied when the user exists (whoever creates that account must be able to grant the binding, see below); an upload may name only users that exist. `group` is `provider-id:group`. `discordRole` needs the Discord provider; the guild id as role id means every member. |
| `bindings[].scope` | `{kind: all}`, `{kind: servers, servers: [names]}` or `{kind: tags, tags: [tags]}`. Servers by name; tags must exist (in `serverTags` or on a server). |
| `providers[]` | `kind: oidc` (`issuer`, `clientId`, `scopes`, `groupClaim`, `allowedEmailDomains`) or `kind: discord` (`id: discord`, `guildId`, `clientId`). `enabled` needs a public URL. |
| `providers[].clientSecretFile` / `clientSecret` | Only a reference: a file path (relative to the config file) or `${ENV_NAME}`. A secret written in the file is refused (`inline_secret`); the Configuration page replaces the value with `<redacted>` in every form (plain, quoted, block, flow, over several lines, behind an anchor or alias), keeps the line count and the `${ENV}` references, and shows a file that does not parse not at all, only the YAML error with line and column. The secret is read at apply time, stored encrypted, and re-read when the secret file changes. In an upload the only file a provider may name is `secrets/<its own id>.secret` (a secret another provider holds is refused). |
| `serverTags[]` | Tags of an existing server (by name). In a file on disk a server that does not exist yet waits; an upload may name only servers that exist. Tags grant access and ban reach. The first time a name resolves, the server's id is remembered: a renamed server stays the entry's server (a `server_renamed` warning asks you to update the file), and another server that takes the old name is never matched. The same holds for `servers` scopes of bindings. When that server is deleted the entry stays as a **tombstone**: it applies to no server and is reported as `server_deleted` (update the file); a server that later takes the name never inherits it. Remove the entry (the next reload drops the pin) before the name means a server again. A binding of the file that named the deleted server keeps its retired id, as a binding made in the UI does, and grants nothing. |
| `adopt: true` | On a role, binding, provider or serverTags entry: take over a UI-owned object (see below). |

## Rules (the same as in the UI)

- The file cannot bind Super admin, or a role that holds every Super admin permission, to a group or Discord role.
- The file cannot leave the host without a Super admin who can log in (also not by switching off local login or a provider
  they depend on). The refused file changes nothing.
- Unknown permissions, roles, providers, servers and tags are errors. A role that leaves the file while bindings made in the UI
  still use it is an error.
- Whoever **uploads** a file in the UI is bound by their own grants (the grant ceiling): they cannot grant more than they hold,
  need `rbac.manage` for roles and bindings, `servers.tags` for tags, may not change accounts that hold more than they do,
  may only read `secrets/<provider id>.secret` of the data directory, may not use `${ENV}` references, may not set
  `publicUrl`, and may name only users and servers that exist. The stored upload remembers its uploader: every later apply
  of it (start, `SIGHUP`, poll, reload button) runs with that account's grants **at that time**. When the uploader is gone,
  disabled or no longer holds `auth.manage`, the file is refused, the last good state stays and the Configuration page says
  why; upload the file again (any account that holds `auth.manage` and the grants it needs) to take it over. A file on disk
  acts with the authority of the host.
- A name the file uses is not free: for a user that does not exist yet, and for **every server name the file uses** (`serverTags`
  entries and `servers` scopes; also a name that does not exist, is pinned to another server or is a tombstone). Whoever creates
  the account (or the server, or renames one onto the name, unless the name is pinned to that very server) hands over what the
  file keeps for it, so the creator must be able to grant it
  (the grant ceiling; Super admin only from a direct Super admin; `servers.tags` for tags), else `403 forbidden` with
  `reason: waiting_binding` or `waiting_tags`. An invite is checked again when it is accepted. A user who holds bindings
  the file owns cannot be deleted in the UI (`409 managed_by_config`).
- **Role names are pinned.** The first time the role name of a binding resolves to a role made in the UI, the role's id is
  remembered: the binding keeps applying to that role whatever it is called later, and renaming another role onto the name
  moves nothing. A role that was renamed is reported as `role_renamed` (a warning; update the file). A role of the file or a
  built-in role resolves by name as before. A pin whose role is gone is dropped and the name is looked up again. Because a
  name that is not pinned yet (the file is refused as a whole, or no role carries the name) will stand for whichever role
  takes it, whoever **makes a role with such a name, renames a role onto it or from it, or adds permissions to such a
  role** hands over the file's bindings of that name, judged with the permissions the role will have: the same grant
  ceiling as for a user, else `403 forbidden` with `reason: waiting_binding`. A config file set through the UI that moves
  a provider to another issuer while keeping the stored client secret is refused (`issuer_secret`): the secret belongs to
  the old issuer, so the upload must bring a new secret file. A file on disk is the host's decision.
- A role that leaves the file takes the API tokens' bindings to it along, with audit rows; a token left with no binding is
  revoked, and the apply names the tokens. A token never keeps a role in the file. An upload that does this needs the
  same ceiling over each token's owner as over a user whose binding it removes (`forbidden_grant` otherwise).
- A file may not define a role named like a built-in role (`builtin_role`). The check of the names it holds always uses the
  built-in definitions, and a file role that shares its name with a role made in the UI is held to the strictest grant (Super
  admin) until the file is fixed. Two entries of `serverTags` that resolve to one server are refused (`server_twice`).

## Ownership and adopt

A file entry that names an object the UI already owns (same role name, provider id, identical binding, tags set in the UI) is an
error that names the object: delete it in the UI, or add `adopt: true` to the entry to hand it over. Settings (`localLogin`,
`identifierRetentionDays`) are owned by the file while they are in it; when they leave the file the value stays and the UI may
change it again. Objects that leave the file are removed (tags are cleared); a provider id that is removed is never reused.

## Applying and reloading

The file is applied at start, on `SIGHUP`, with the reload button (`auth.manage`) and when its modification time (or that of a
secret file) changes (polled every 5 s). Secret files are read before any lock is taken and opened without blocking
(a FIFO or a device is refused as "not a regular file"). A reload never reads a file under a lock: when what was read ahead does not fit the file any more (it changed meanwhile) the locks are released and the files are read again once; the reload button answers `file_changed` ("try again"), and the poll retries. The poll compares the modification time and size of what was actually read, so a secret rotated while a reload waited for its lock is read again at the next poll. Once a change is committed it is final. The services then re-read the database, with a bounded retry; if that keeps failing, what the change took away (bindings, roles, permissions) is cut in memory at once, so memory never grants more than was committed, the status stays failed (`reload_failed`) and the poll retries the rebuild every few seconds; no new file is planned until it succeeded. Sessions still end. Applying is one database transaction, a diff against what the file owned before; sessions,
streams and tokens of affected users end as for UI changes; every change writes one audit row with actor `config file`
(global rows name the role and the scope kind, never servers or tags). A reload without a change writes nothing.

### Uploads stay uploads

After an upload, `<data>/config.yaml` keeps running with its uploader's grants: editing the file in the data directory by hand does not make it a host file (the edit is judged as the uploader's, which fails closed). Use `-config` for host authority. A Super admin can switch the stored upload to host mode: Configuration page, "Switch to host mode" (with a confirmation), or `POST /api/config/host-mode`. It clears the uploader, writes the audit row `config.host_mode` and reloads the file at once, now with host authority; a new upload makes it an upload again. The uploader is written only after the file was stored (a failed rename changes nothing; a failed write of the uploader restores the previous file).

### Secrets the host placed

A `secrets/<id>.secret` that the host put there before a provider of that id exists can be claimed by an upload that creates that provider (with any issuer): the check `secret_shared` only covers secrets already in use. The host decides what lies in `secrets/`; do not place a secret there for a provider that should not exist yet.

A bad file is never partly applied: the last good configuration keeps running, the error (file:line:column and what is wrong)
is in the log, the audit log and the Configuration page. At start a bad file leaves what the database holds.

## Checking a file

```
rcon-commander -check-config commander.yaml
commander.yaml:12:19: unknown permission "servers.fly"
```

Exit status 1 with `file:line:column: message` lines. It checks syntax, fields, rules of the format and that secret
references work. What needs the database (users, ownership, lockout, the grant ceiling) is checked when the file is applied;
"Check" on the Configuration page does that dry run without writing.

## Moving a UI setup into a file

Configuration page, "Export": UI-owned roles, bindings, providers and server tags as YAML in this format, each entry with
`adopt: true`, secrets as `clientSecretFile: secrets/<id>.secret` placeholders (put each secret into that file, next to the
config file). Start the commander with `-config` on that file (or paste it) and the objects become owned by the file. API
tokens, users and settings are not part of the export.

## Problem codes

`yaml`, `type`, `unknown_field`, `duplicate_key`, `version`, `range`, `unknown_permission`, `permission_dependency`,
`builtin_role`, `role_conflict`, `role_in_use`, `binding_conflict`, `provider_conflict`, `tags_conflict`, `unknown_role`,
`unknown_provider`, `unknown_server`, `unknown_tag`, `group_super_admin`, `lockout`, `inline_secret`, `secret_file`,
`secret_env`, `secret_env_upload`, `secret_file_provider`, `secret_shared`, `public_url_required`, `public_url_upload`,
`unknown_user` (upload only), `forbidden_grant`, `issuer_secret` (upload only); the stored upload's refusals `uploader_gone`, `uploader_disabled`,
`uploader_no_access`; `server_twice`, `file_changed`, `broken_state`, `name_unconfirmed`; warnings `server_renamed`, `role_renamed`, `server_deleted`, `token_bindings_removed`, `reload_failed`, `restart_required`. Messages are
English text for the host.

`broken_state`: the commander remembers in its database which settings the file owns (`config_owned_settings`) and which
server and role each of its names means (`config_server_pins`, `config_role_pins`). The value the message names is damaged.
It is not taken for "nothing": a name could then mean another server than before. The cause is in the log. Run
`rcon-commander -repair-config-state` on the host (with `-data` or the database options), then reload the file. What can
be read of the value is kept.

`name_unconfirmed`: what a name stood for was lost with such a value. Looked up again it could mean another role or server
than before, one with more rights, so the file is refused until a person decides. If the role or server has another name
now, write that name into the file. Then confirm it on the host, for example
`rcon-commander -confirm-config-names "role:Staff" "server:EU One"` (the message gives the argument; options such as `-data`
stand before it). The command says what each name means from now on, for a role with its permissions. Then reload the file.
