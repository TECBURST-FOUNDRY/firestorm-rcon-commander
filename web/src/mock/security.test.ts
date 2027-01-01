// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { createMockTransport } from './index'
import type { Role, Security, TokenInfo } from '../api/types'
import { MOCK_LOCK_CAP, MOCK_TOTP_CODE } from './security'

const code = (p: Promise<unknown>) =>
  p.then(
    () => 'ok',
    (e) => `${e.code}${e.params?.field ? ':' + e.params.field : ''}`,
  )
const as = async (name: string) => {
  const t = createMockTransport()
  await t.request('POST', '/auth/login', { username: name, password: 'x' })
  return t
}

/** an explicit reauth: the login alone does not let a full session add a factor */
const reauth = (t: Awaited<ReturnType<typeof as>>) =>
  t.request('POST', '/account/reauth', { method: 'password', value: 'x' })

describe('mock second factor', () => {
  it('enrols an authenticator app, then the login has a second step and recovery codes work once', async () => {
    const t = await as('viewer')
    expect(await code(t.request('POST', '/account/totp'))).toBe('reauth_required')
    await reauth(t)
    await t.request('POST', '/account/totp')
    expect(await code(t.request('POST', '/account/totp/confirm', { code: '000000' }))).toBe('invalid_code')
    const done = await t.request<{ recoveryCodes: string[] }>('POST', '/account/totp/confirm', { code: MOCK_TOTP_CODE })
    expect(done.recoveryCodes).toHaveLength(10)
    await t.request('POST', '/auth/logout')
    const out = await t.request<{ twoFactor: { methods: string[] } }>('POST', '/auth/login', {
      username: 'viewer',
      password: 'x',
    })
    expect(out.twoFactor.methods).toEqual(['totp', 'recovery'])
    expect(await code(t.request('GET', '/auth/me'))).toBe('unauthorized')
    expect(await code(t.request('POST', '/auth/2fa', { method: 'totp', code: '111111' }))).toBe('invalid_code')
    await t.request('POST', '/auth/2fa', { method: 'recovery', code: done.recoveryCodes[0] })
    expect((await t.request<Security>('GET', '/account/security')).recoveryLeft).toBe(9)
    await t.request('POST', '/auth/logout')
    await t.request('POST', '/auth/login', { username: 'viewer', password: 'x' })
    expect(await code(t.request('POST', '/auth/2fa', { method: 'recovery', code: done.recoveryCodes[0] }))).toBe(
      'invalid_code',
    )
  })
  it('a role that requires two-factor gives an enrolment-only session that does nothing else', async () => {
    const a = await as('admin')
    const t = a // one mock instance: its accounts are shared by the sessions that follow
    await a.request('PATCH', '/roles/viewer', { requireTwoFactor: true })
    expect(
      (await a.request<{ roles: Role[] }>('GET', '/roles')).roles.find((r) => r.id === 'viewer')?.requireTwoFactor,
    ).toBe(true)
    await a.request('POST', '/auth/logout')
    await t.request('POST', '/auth/login', { username: 'viewer', password: 'x' })
    expect(await t.request<{ stage: string; servers: object }>('GET', '/auth/me')).toMatchObject({
      stage: 'enrol',
      servers: {},
    })
    expect(await code(t.request('GET', '/servers'))).toBe('two_factor_required')
    expect(await code(t.request('GET', '/tokens'))).toBe('two_factor_required')
    await t.request('POST', '/account/totp')
    await t.request('POST', '/account/totp/confirm', { code: MOCK_TOTP_CODE })
    expect(await t.request<{ stage: string }>('GET', '/auth/me')).toMatchObject({ stage: 'full' })
    expect(await code(t.request('DELETE', '/account/totp'))).toBe('two_factor_required') // the last factor of a required account
    // the admin may reset it, never their own
    await t.request('POST', '/auth/logout')
    await a.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    expect(await code(a.request('DELETE', '/users/u_admin/two-factor'))).toBe('forbidden')
    await a.request('DELETE', '/users/u_viewer/two-factor')
  })
  it('passkeys: enrol in the simulated flow, sign in with the passkey alone only when allowed', async () => {
    const t = await as('viewer')
    await reauth(t)
    await t.request('POST', '/account/passkeys/begin', { name: 'Laptop' })
    expect(await code(t.request('POST', '/account/passkeys/finish', {}))).toBe('invalid_passkey')
    await t.request('POST', '/account/passkeys/begin', { name: 'Laptop' })
    const r = await t.request<{ recoveryCodes: string[] }>('POST', '/account/passkeys/finish', { simulated: true })
    expect(r.recoveryCodes).toHaveLength(10)
    await t.request('POST', '/auth/logout')
    expect(await code(t.request('POST', '/auth/passkey/finish', { simulated: true }))).toBe('invalid_credentials')
    // the passkey is a second factor at the next login
    const out = await t.request<{ twoFactor: { methods: string[] } }>('POST', '/auth/login', {
      username: 'viewer',
      password: 'x',
    })
    expect(out.twoFactor.methods).toContain('passkey')
    await t.request('POST', '/auth/2fa/passkey/finish', { simulated: true })
    expect(await t.request<{ user: string }>('GET', '/auth/me')).toMatchObject({ user: 'viewer' })
  })
})

describe('mock second-factor lock and provider reauth', () => {
  it('locks authenticator codes after too many wrong answers, recovery codes still work', async () => {
    const t = await as('viewer')
    await reauth(t)
    await t.request('POST', '/account/totp')
    const done = await t.request<{ recoveryCodes: string[] }>('POST', '/account/totp/confirm', { code: MOCK_TOTP_CODE })
    await t.request('POST', '/auth/logout')
    await t.request('POST', '/auth/login', { username: 'viewer', password: 'x' })
    for (let i = 0; i < MOCK_LOCK_CAP; i++)
      expect(await code(t.request('POST', '/auth/2fa', { method: 'totp', code: '111111' }))).toBe('invalid_code')
    expect(await code(t.request('POST', '/auth/2fa', { method: 'totp', code: MOCK_TOTP_CODE }))).toBe(
      'second_factor_locked',
    )
    await t.request('POST', '/auth/2fa', { method: 'recovery', code: done.recoveryCodes[0] })
    expect((await t.request<Security>('GET', '/account/security')).twoFactorLockedUntil).toBeTruthy()
  })
  it('a provider account needs the provider login again once its session is stale, for tokens', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/mock-provider-login', { provider: 'keycloak', identity: 'mods' })
    const body = { name: 'ci', bindings: [{ roleId: 'viewer', scope: { kind: 'tags', tags: ['eu'] } }] }
    // the provider login itself is fresh (the check does not answer 428; this account may hold no grant to pass the rest)
    expect(await t.request('POST', '/tokens', body).catch((e) => e.code)).not.toBe('reauth_required')
    ;(globalThis as { __mockAgeSession?: () => void }).__mockAgeSession?.()
    const err = await t.request('POST', '/tokens', body).catch((e) => e)
    expect(err).toMatchObject({ status: 428, code: 'reauth_required', params: { method: 'provider' } })
    await t.request('POST', '/auth/mock-provider-reauth', {})
    expect(await t.request('POST', '/tokens', body).catch((e) => e.code)).not.toBe('reauth_required')
  })
})

describe('mock API tokens', () => {
  it('creates a token within the ceiling, shows it once, lists and revokes it', async () => {
    const t = await as('mod')
    const made = await t
      .request<{ token: string; info: TokenInfo }>('POST', '/tokens', {
        name: 'ci',
        bindings: [{ roleId: 'viewer', scope: { kind: 'tags', tags: ['eu'] } }],
      })
      .catch((e) => e)
    expect(made.token ?? made.code).toBeTruthy()
    expect(
      await code(
        t.request('POST', '/tokens', { name: 'big', bindings: [{ roleId: 'admin', scope: { kind: 'all' } }] }),
      ),
    ).toBe('forbidden')
    const a = await as('admin')
    expect(
      await code(
        a.request('POST', '/tokens', { name: 'x', bindings: [{ roleId: 'super_admin', scope: { kind: 'all' } }] }),
      ),
    ).toBe('token_role')
    const mk = await a.request<{ token: string; info: TokenInfo }>('POST', '/tokens', {
      name: 'ci',
      bindings: [{ roleId: 'moderator', scope: { kind: 'all' } }],
    })
    expect(mk.token).toMatch(/^rct_/)
    expect((await a.request<TokenInfo[]>('GET', '/tokens'))[0]).toMatchObject({ name: 'ci', status: 'live' })
    expect(JSON.stringify(await a.request('GET', '/tokens'))).not.toContain(mk.token)
    await a.request('DELETE', `/tokens/${mk.info.id}`)
    expect((await a.request<TokenInfo[]>('GET', '/tokens'))[0]).toMatchObject({ status: 'revoked' })
    expect(
      await code(
        a.request('POST', '/tokens', {
          name: 'long',
          expiresInDays: 400,
          bindings: [{ roleId: 'viewer', scope: { kind: 'all' } }],
        }),
      ),
    ).toBe('bad_request:expiresInDays')
  })
})
