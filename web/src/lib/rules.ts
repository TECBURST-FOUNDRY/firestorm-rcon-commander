// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Validation rules and error helpers that mirror docs/api.md. Pure, so they are unit tested.

export const PASSWORD_MIN_BYTES = 12
export const PASSWORD_MAX_BYTES = 72
export const MAX_BAN_MINUTES = 5256000 // ten years

export const byteLength = (s: string) => new TextEncoder().encode(s).length

/** Panel password: 12 to 72 bytes (bcrypt limit), counted in bytes not characters. */
export function checkNewPassword(s: string): 'ok' | 'short' | 'long' {
  const n = byteLength(s)
  return n < PASSWORD_MIN_BYTES ? 'short' : n > PASSWORD_MAX_BYTES ? 'long' : 'ok'
}

/**
 * Editing a server: the stored RCON password is never sent to a new address,
 * so a changed host or RCON port needs the password in the same request.
 */
export function passwordRequired(
  initial: { host: string; rconPort: number } | undefined,
  host: string,
  rconPort: string,
): boolean {
  if (!initial) return true
  return host.trim() !== initial.host || Number(rconPort) !== initial.rconPort
}

type ApiErr = { code?: string; params?: Record<string, string> } | undefined

/** `params.field` of a `400 bad_request`, if the API named one. */
export const errorField = (e: unknown): string | undefined => {
  const x = e as ApiErr
  return x?.code === 'bad_request' ? x.params?.field : undefined
}

/** `400 no_identifier`: nothing to match but (maybe) an IP. */
export const isNoIdentifier = (e: unknown) => (e as ApiErr)?.code === 'no_identifier'

/** `403 forbidden` because the panel was opened through a host name it is not set up for. */
export const isHostForbidden = (e: unknown) => {
  const x = e as ApiErr
  return x?.code === 'forbidden' && x.params?.reason === 'host'
}
