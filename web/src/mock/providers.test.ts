// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { createMockTransport } from './index'
import type {
  AdminUser,
  AuthMe,
  GroupBindingsAnswer,
  LoginProviders,
  ProvidersAnswer,
  TestLoginResult,
} from '../api/types'

const code = (p: Promise<unknown>) =>
  p.then(
    () => 'ok',
    (e) => `${e.code}${e.params?.field ? ':' + e.params.field : ''}`,
  )

describe('mock login providers', () => {
  it('a new person logs in at a provider and waits; an admin grants access with a binding', async () => {
    const t = createMockTransport()
    const list = await t.request<LoginProviders>('GET', '/auth/providers')
    expect(list.providers.map((p) => p.id)).toEqual(['keycloak', 'discord'])
    await t.request('POST', '/auth/mock-provider-login', { provider: 'keycloak', identity: 'new' })
    const me = await t.request<AuthMe>('GET', '/auth/me')
    expect(me).toMatchObject({ provider: 'keycloak', waiting: true, globalPermissions: [] })
    expect(await code(t.request('GET', '/users'))).toBe('forbidden')
    await t.request('POST', '/auth/logout')
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    const waiting = (await t.request<AdminUser[]>('GET', '/users')).find((u) => u.provider === 'keycloak')!
    expect(waiting.status).toBe('waiting')
    await t.request('POST', `/users/${waiting.id}/bindings`, { roleId: 'viewer', scope: { kind: 'all' } })
    expect((await t.request<AdminUser>('GET', `/users/${waiting.id}`)).status).toBe('active')
  })
  it('a group binding gives access to its holders and cannot be Super admin', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    expect(
      await code(
        t.request('POST', '/group-bindings', {
          subject: 'group:keycloak:mods',
          roleId: 'super_admin',
          scope: { kind: 'all' },
        }),
      ),
    ).toBe('bad_request:subject')
    expect(
      await code(
        t.request('POST', '/group-bindings', { subject: 'user:u_admin', roleId: 'viewer', scope: { kind: 'all' } }),
      ),
    ).toBe('bad_request:subject')
    await t.request('POST', '/group-bindings', {
      subject: 'group:keycloak:mods',
      roleId: 'viewer',
      scope: { kind: 'all' },
    })
    await t.request('POST', '/auth/logout')
    await t.request('POST', '/auth/mock-provider-login', { provider: 'keycloak', identity: 'mods' })
    expect((await t.request<AuthMe>('GET', '/auth/me')).waiting).toBe(false)
  })
  it('the group form gets every provider, with the Discord server id, and the mock refuses a role name', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    const a = await t.request<GroupBindingsAnswer>('GET', '/group-bindings')
    expect(a.providers.map((p) => `${p.id}:${p.kind}`)).toEqual(
      expect.arrayContaining(['keycloak:oidc', 'discord:discord']),
    )
    const guild = a.providers.find((p) => p.kind === 'discord')!.guildId!
    expect(guild).toMatch(/^\d{5,25}$/)
    expect(JSON.stringify(a.providers)).not.toMatch(/clientId|secret/i)
    for (const subject of [`discord:${guild}:Moderators`, 'discord:123456:900000000000001']) {
      expect(
        await code(t.request('POST', '/group-bindings', { subject, roleId: 'viewer', scope: { kind: 'all' } })),
      ).toBe('bad_request:subject')
    }
    await t.request('POST', '/group-bindings', {
      subject: `discord:${guild}:900000000000009`,
      roleId: 'viewer',
      scope: { kind: 'all' },
    })
  })
  it('test login shows the identity and the bindings and nothing else, once', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    await t.request('POST', '/providers/keycloak/test')
    const r = await t.request<TestLoginResult>('GET', '/providers/test-result')
    expect(r.groups).toContain('group:keycloak:mods')
    expect(await code(t.request('GET', '/providers/test-result'))).toBe('not_found')
  })
  it('the secret is write-only and local login can be switched off except for admin', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    const all = await t.request<ProvidersAnswer>('GET', '/providers')
    expect(JSON.stringify(all)).not.toContain('clientSecret"')
    expect(all.providers[0]!.clientSecretSet).toBe(true)
    await t.request('PUT', '/auth/local-login', { enabled: false })
    await t.request('POST', '/auth/logout')
    expect(await code(t.request('POST', '/auth/login', { username: 'viewer', password: 'x' }))).toBe(
      'invalid_credentials',
    )
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
  })
  it('a changed issuer needs a new client secret in the same request, as the server demands', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    await t.request('POST', '/providers', {
      id: 'corp',
      kind: 'oidc',
      name: 'Corp',
      issuer: 'https://id.example.org',
      clientId: 'c',
      clientSecret: 's',
    })
    expect(await code(t.request('PATCH', '/providers/corp', { issuer: 'https://other.example.org' }))).toBe(
      'bad_request:clientSecret',
    )
    await t.request('PATCH', '/providers/corp', { issuer: 'https://id.example.org', name: 'Corp 2' })
    await t.request('PATCH', '/providers/corp', { issuer: 'https://other.example.org', clientSecret: 'new' })
  })
  it('every provider has its own redirect URI', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    const all = await t.request<ProvidersAnswer>('GET', '/providers')
    expect(all.callbackBase).toMatch(/\/api\/auth\/callback\/$/)
    for (const p of all.providers) expect(p.redirectUri).toBe(all.callbackBase + p.id)
  })
  it('the id discord is reserved for Discord, and a role with every Super admin permission cannot go to a group', async () => {
    const t = createMockTransport()
    await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
    await t.request('DELETE', '/providers/discord')
    expect(
      await code(
        t.request('POST', '/providers', {
          id: 'discord',
          kind: 'oidc',
          name: 'Fake',
          issuer: 'https://id.example.org',
          clientId: 'c',
          clientSecret: 's',
        }),
      ),
    ).toBe('bad_request')
    const { roles } = await t.request<{ roles: { id: string; permissions: string[] }[] }>('GET', '/roles')
    const all = roles.find((r) => r.id === 'super_admin')!.permissions
    const made = await t.request<{ id: string }>('POST', '/roles', { name: 'Everything', permissions: all })
    expect(
      await code(
        t.request('POST', '/group-bindings', {
          subject: 'group:keycloak:ops',
          roleId: made.id,
          scope: { kind: 'all' },
        }),
      ),
    ).toBe('group_super_admin')
  })
})
