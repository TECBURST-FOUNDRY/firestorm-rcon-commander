// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Identifiers without the permission arrive as opaque keys (docs/api.md "Identifier keys").
import type { IdKeys } from '../api'

/**
 * The key of one identifier kind, for `Sensitive`'s `keyed` prop: undefined when the
 * row carries no keys (the viewer sees values, or nothing is known), '' when keys are
 * sent but this identifier is unknown.
 */
export const keyed = (o: { keys?: IdKeys }, kind: keyof IdKeys): string | undefined =>
  o.keys ? (o.keys[kind] ?? '') : undefined

/** True when a row's identifiers were replaced by keys (no values, keys present). */
export const isRedacted = (o: { keys?: IdKeys; ip: string; hwid: string; uuid: string; steamId: string }) =>
  !!o.keys && !o.ip && !o.hwid && !o.uuid && !o.steamId

/** For `Sensitive`'s `keyed` prop on a ban row: 'known' when the ban holds that identifier but the value is not sent, '' when it holds none, undefined when values are sent. */
export const knownOf = (
  b: { known?: { ip?: boolean; hwid?: boolean; uuid?: boolean; steamId?: boolean } },
  kind: 'ip' | 'hwid' | 'uuid' | 'steamId',
): string | undefined => (b.known ? (b.known[kind] ? 'known' : '') : undefined)
