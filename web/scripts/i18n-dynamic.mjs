// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Keys built at runtime (template literals, ternaries) that the static scan cannot see.
const group = (prefix, names) => names.map((n) => prefix + n)
const CODES = ['unauthorized', 'forbidden', 'bad_request', 'not_found', 'invalid_password', 'too_many_attempts', 'rcon_not_connected', 'rcon_timeout', 'rcon_error', 'invalid_player', 'invalid_map', 'missing_text', 'unknown_action', 'runtime_unavailable', 'runtime_failed', 'server_name_taken', 'invalid_server', 'ban_not_found', 'no_identifier', 'internal', 'unknown', 'network', 'invalid_credentials']

export const DYNAMIC_KEYS = [
  ...group('errors.', CODES),
  ...group('errors.field_', ['password', 'updateCommand', 'durationMinutes', 'next', 'permissions', 'scope', 'name', 'username', 'displayName', 'bindings', 'subject']),
  'errors.forbidden_grant',
  ...group('errors.', ['user_taken', 'user_disabled', 'role_name_taken', 'role_in_use', 'lockout', 'role_builtin', 'invite_invalid', 'invalid_setup_code', 'provider_user', 'provider_id_taken', 'provider_name_taken', 'issuer_locked', 'public_url_required', 'group_super_admin', 'invalid_code', 'two_factor_expired', 'two_factor_required', 'reauth_required', 'totp_active', 'no_public_url', 'no_passkey', 'too_many_passkeys', 'invalid_passkey', 'passkey_exists', 'no_second_factor', 'reauth_method', 'token_role', 'too_many_tokens', 'managed_by_config', 'managed_by_config_role', 'managed_by_config_binding', 'managed_by_config_provider', 'managed_by_config_tags', 'managed_by_config_setting', 'config_invalid', 'config_readonly', 'config_none', 'config_state_broken']),
  ...group('twofactor.notDone_', ['other_sessions', 'recovery_codes', 'full_session']),
  ...group('sessions.method_', ['password', 'password_totp', 'password_recovery', 'password_passkey', 'passkey', 'provider']),
  ...group('tokens.status_', ['live', 'expired', 'revoked']),
  ...group('login.err_', ['state', 'not_in_guild', 'domain', 'no_public_url', 'disabled', 'token', 'exchange', 'provider', 'denied', 'throttled', 'capacity', 'account_disabled']),
  ...group('providers.kind_', ['oidc', 'discord']),
  ...group('providers.new_', ['oidc', 'discord']),
  ...group('scope.kind_', ['all', 'servers', 'tags']),
  ...group('users.status_', ['active', 'disabled', 'invited', 'waiting']),
  ...group('access.reason_', ['no_grant', 'outside_scope', 'global_needs_all', 'needs_identifiers', 'unknown_server', 'unknown_permission', 'disabled']),
  ...group('perm.group_', ['players', 'chat_log', 'map_server', 'bans', 'history_audit', 'admin']),
  ...group('perm.', ['servers_view', 'log_view', 'history_view', 'players_view_identifiers', 'players_kick', 'players_ban', 'players_mute', 'players_message', 'players_manage', 'chat_send', 'map_manage', 'console_run', 'server_runtime', 'server_update', 'server_settings', 'bans_view', 'bans_lift', 'audit_view', 'servers_create', 'servers_delete', 'servers_connection', 'servers_update_command', 'servers_tags', 'users_manage', 'rbac_manage', 'auth_manage', 'settings_manage']),
  ...group('roles.desc_', ['viewer', 'moderator', 'admin', 'super_admin']),
  'errors.forbidden_host', 'errors.forbidden_reach', 'errors.field_reach', 'errors.field_aliasKeys',
  ...group('state.', ['online', 'connecting', 'offline', 'auth_failed']),
  ...group('service.', ['active', 'inactive', 'failed', 'activating', 'unknown']),
  ...group('service.done_', ['start', 'stop', 'restart', 'restart_when_empty', 'update_when_empty', 'cancel_pending']),
  ...group('pending.', ['restart', 'update', 'restartLong', 'updateLong']),
  ...group('keys.', ['ctrl', 'shift', 'space', 'enter']),
  ...group('palette.group_', ['nav', 'server', 'actions']),
  ...group('nav.', ['primary', 'admin', 'account']),
  ...group('tabs.', ['players', 'chat', 'log', 'console', 'map', 'service', 'history', 'settings']),
  ...group('kind.', ['chat', 'player', 'admin', 'vote', 'map', 'game', 'rcon', 'panel', 'other']),
  ...group('duration.', ['h1', 'd1', 'd7', 'd30', 'perm']),
  ...group('sensitive.', ['ip', 'hwid', 'uuid', 'steam']),
  ...group('reach.', ['server', 'tags', 'all']),
  'reach.allHint', 'reach.tagsHint',
  ...group('server.hint_', ['connecting', 'offline', 'auth_failed']),
  ...group('players.reason_', ['teamkilling', 'spam', 'abuse', 'cheating', 'afk', 'rules']),
  ...group('players.done_', ['kick', 'forcekick', 'mute', 'unmute', 'kill', 'team', 'spectate', 'unspectate', 'warn', 'message', 'ban']),
  ...group('players.sort_', ['score', 'kd', 'kills', 'deaths', 'ping', 'name', 'team']),
  ...group('bans.f_', ['active', 'inactive', 'all']),
  ...group('banBy.', ['hwid', 'steamId', 'uuid', 'ip']),
  ...group('bans.s_', ['active', 'expired', 'lifted']),
  'players.warnTitle', 'players.messageTitle', 'players.warnLabel', 'players.messageLabel',
  ...group('settings.live_', ['serverName', 'map', 'version', 'gamePort', 'playerLimit', 'vehicleLimit', 'mineLimit', 'timeLimit', 'bots', 'crates', 'passworded', 'competitive', 'steamRequired', 'privateMessages']),
  'map.changed', 'map.ended', 'map.swapped', 'fleet.sortName',
]
