// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { ApiError } from '../api/transport'
import { errorMessage, grantErrorMessage } from '../i18n'
import { checkNewPassword, errorField, isHostForbidden, isNoIdentifier, passwordRequired } from './rules'

describe('passwordRequired (edit server)', () => {
  const initial = { host: 'eu1.example.com', rconPort: 7777 }
  it('is not needed while host and port are unchanged', () => {
    expect(passwordRequired(initial, 'eu1.example.com', '7777')).toBe(false)
    expect(passwordRequired(initial, '  eu1.example.com ', '7777')).toBe(false)
  })
  it('is needed when the host or the RCON port changes', () => {
    expect(passwordRequired(initial, 'eu2.example.com', '7777')).toBe(true)
    expect(passwordRequired(initial, 'eu1.example.com', '7778')).toBe(true)
  })
  it('is always needed without a saved server (add)', () => expect(passwordRequired(undefined, 'x', '1')).toBe(true))
})

describe('checkNewPassword', () => {
  it('counts bytes, 12 to 72', () => {
    expect(checkNewPassword('a'.repeat(11))).toBe('short')
    expect(checkNewPassword('a'.repeat(12))).toBe('ok')
    expect(checkNewPassword('a'.repeat(72))).toBe('ok')
    expect(checkNewPassword('a'.repeat(73))).toBe('long')
    expect(checkNewPassword('ä'.repeat(36))).toBe('ok') // 72 bytes
    expect(checkNewPassword('ä'.repeat(37))).toBe('long')
    expect(checkNewPassword('ä'.repeat(5))).toBe('short') // 10 bytes
  })
})

describe('API error helpers', () => {
  it('reads the field of a bad_request only', () => {
    expect(errorField(new ApiError(400, 'bad_request', { field: 'password' }))).toBe('password')
    expect(errorField(new ApiError(400, 'invalid_server', { field: 'unit' }))).toBeUndefined()
  })
  it('recognises no_identifier and the host 403', () => {
    expect(isNoIdentifier(new ApiError(400, 'no_identifier'))).toBe(true)
    expect(isNoIdentifier(new ApiError(400, 'bad_request'))).toBe(false)
    expect(isHostForbidden(new ApiError(403, 'forbidden', { reason: 'host' }))).toBe(true)
    expect(isHostForbidden(new ApiError(403, 'forbidden'))).toBe(false)
  })
  it('translates field errors, the host 403, no_identifier and internal', () => {
    const generic = errorMessage(new ApiError(400, 'bad_request'))
    for (const field of ['password', 'updateCommand', 'durationMinutes', 'next']) {
      const m = errorMessage(new ApiError(400, 'bad_request', { field }))
      expect(m, field).not.toBe(generic)
      expect(m).not.toContain('field_')
    }
    expect(errorMessage(new ApiError(400, 'bad_request', { field: 'other' }))).toBe(generic)
    expect(errorMessage(new ApiError(403, 'forbidden', { reason: 'host' }))).toMatch(/host name/)
    expect(errorMessage(new ApiError(403, 'forbidden'))).not.toMatch(/host name/)
    const unknown = errorMessage(new ApiError(418, 'zzz'))
    expect(errorMessage(new ApiError(400, 'no_identifier'))).not.toBe(unknown)
    expect(errorMessage(new ApiError(500, 'internal'))).not.toBe(unknown)
  })
})

describe('grantErrorMessage', () => {
  const refused = new ApiError(403, 'forbidden', { reason: 'grant' })
  it('explains that a group never authorises a direct grant, for provider accounts only', () => {
    expect(grantErrorMessage(refused, false)).toBe(errorMessage(refused))
    expect(grantErrorMessage(refused, true)).toMatch(/through a group/)
    expect(grantErrorMessage(new ApiError(403, 'forbidden', { reason: 'self' }), true)).not.toMatch(
      /group or Discord role/,
    )
  })
})
