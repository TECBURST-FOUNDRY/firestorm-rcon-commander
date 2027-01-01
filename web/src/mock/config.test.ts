// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { createMockTransport } from './index'
import { checkConfig, exportYaml } from './config'
import type { ConfigAnswer, ConfigCheck, ProvidersAnswer, Role, ServerSummary } from '../api/types'

const fail = (p: Promise<unknown>) =>
  p.then(
    () => ({ code: 'ok' }) as { code: string; status?: number; params?: Record<string, string>; body?: unknown },
    (e) => e,
  )
const admin = async (config?: 'ui' | 'flag') => {
  const t = createMockTransport(undefined, { config })
  await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
  return t
}
const deps = { userExists: (n: string) => n === 'mod', serverExists: () => true }

describe('checkConfig', () => {
  it('an empty file and a missing version are reported at line 1', () => {
    expect(checkConfig('# nothing\n', deps).problems).toMatchObject([{ line: 1, column: 1, code: 'empty' }])
    expect(checkConfig('roles: []\n', deps).problems).toMatchObject([{ line: 1, column: 1, code: 'version_missing' }])
  })
  it('a wrong version points at the value', () => {
    expect(checkConfig('roles: []\nversion: 2\n', deps).problems).toMatchObject([
      { line: 2, column: 10, code: 'version' },
    ])
  })
  it('an unknown permission reports line and column, in a list and in brackets', () => {
    const t =
      'version: 1\nroles:\n  - name: A\n    permissions:\n      - servers.view\n      - players.nuke\n  - name: B\n    permissions: [log.view, bans.zap]\n'
    expect(checkConfig(t, deps).problems.map((p) => [p.line, p.column, p.code])).toEqual([
      [6, 9, 'unknown_permission'],
      [8, 29, 'unknown_permission'],
    ])
  })
  it('an inline client secret is refused, a ${ENV} one only through an upload', () => {
    const t = (v: string) =>
      `version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    clientId: x\n    clientSecret: ${v}\n`
    expect(checkConfig(t('hunter2'), deps).problems).toMatchObject([{ line: 7, column: 19, code: 'inline_secret' }])
    expect(checkConfig(t('${KC_SECRET}'), deps).problems).toMatchObject([
      { line: 7, column: 19, code: 'secret_env_upload' },
    ])
    expect(checkConfig(t('${KC_SECRET}'), deps, false).problems).toEqual([])
  })
  it('a tab and an unknown key are reported', () => {
    expect(checkConfig('version: 1\nroles:\n\t- name: A\n', deps).problems).toMatchObject([
      { line: 3, column: 1, code: 'yaml' },
    ])
    expect(checkConfig('version: 1\nrolez: []\n', deps).problems).toMatchObject([
      { line: 2, column: 1, code: 'unknown_key' },
    ])
  })
  it('a file on disk may wait for users, one set in the UI names only what exists', () => {
    const t =
      'version: 1\nroles:\n  - name: A\n    permissions: [log.view]\nbindings:\n  - role: A\n    user: ghost\n    scope: { kind: all }\n  - role: A\n    user: mod\n    scope: { kind: all }\nsettings:\n  identifierRetentionDays: 30\n'
    const r = checkConfig(t, deps, false)
    expect(r.problems).toEqual([])
    expect(r.changes.map((c) => `${c.kind}:${c.name}`)).toEqual([
      'setting:identifierRetentionDays',
      'role:A',
      'binding:A / ghost',
      'binding:A / mod',
    ])
    expect(r.pending).toEqual([{ kind: 'user', name: 'ghost', line: 7, column: 11 }])
    expect(checkConfig(t, deps).problems).toMatchObject([
      { line: 7, column: 11, code: 'unknown_user', message: expect.stringContaining('create the user first') },
    ])
  })
  it('an upload names only existing servers, no public URL, and only secrets/<id>.secret', () => {
    expect(
      checkConfig('version: 1\nserverTags:\n  - server: Nowhere\n    tags: [eu]\n', {
        ...deps,
        serverExists: () => false,
      }).problems,
    ).toMatchObject([{ line: 3, code: 'unknown_server', message: expect.stringContaining('create the server first') }])
    expect(checkConfig('version: 1\nsettings:\n  publicUrl: https://evil.example\n', deps).problems).toMatchObject([
      { line: 3, code: 'public_url_upload' },
    ])
    expect(checkConfig('version: 1\nsettings:\n  publicUrl: https://evil.example\n', deps, false).problems).toEqual([])
    const prov = (f: string) =>
      `version: 1\nproviders:\n  - id: evil\n    kind: oidc\n    name: Evil\n    issuer: https://a.example\n    clientId: x\n    clientSecretFile: ${f}\n`
    expect(checkConfig(prov('secrets/discord.secret'), deps).problems).toMatchObject([
      { line: 8, code: 'secret_file_provider' },
    ])
    expect(checkConfig(prov('secrets/evil.secret'), deps).problems).toEqual([])
  })
})

describe('mock configuration endpoints', () => {
  it('GET shows the sample file, the locked objects and nothing owned in UI mode', async () => {
    const t = await admin()
    const c = await t.request<ConfigAnswer>('GET', '/config')
    expect(c.status).toMatchObject({ source: 'ui', readOnly: false, error: null })
    expect(c.content).toContain('version: 1')
    expect(c.owned).toEqual([])
    expect(c.managed).toEqual({ roles: 1, bindings: 2, providers: 1, serverTags: 1 })
    expect(c.retentionDays).toBe(0)
  })
  it('needs auth.manage', async () => {
    const t = createMockTransport('moderator')
    await t.request('POST', '/auth/login', { username: 'mod', password: 'x' })
    expect((await fail(t.request('GET', '/config'))).code).toBe('forbidden')
  })
  it('validate reports problems and the planned changes, PUT stores or answers 422 with the problems', async () => {
    const t = await admin()
    const bad = await t.request<ConfigCheck>('POST', '/config/validate', {
      content: 'version: 1\nroles:\n  - name: A\n    permissions: [x.y]\n',
    })
    expect(bad.ok).toBe(false)
    expect(bad.problems[0]).toMatchObject({ line: 4, column: 19, code: 'unknown_permission' })
    const e = await fail(t.request('PUT', '/config', { content: 'roles: []' }))
    expect(e).toMatchObject({ status: 422, code: 'config_invalid', body: { problems: [{ code: 'version_missing' }] } })
    expect((await t.request<ConfigAnswer>('GET', '/config')).content).toContain('Event moderator') // nothing changed
    const ok = await t.request<{ changes: unknown[]; status: { trigger: string; changes: number } }>('PUT', '/config', {
      content: 'version: 1\nroles:\n  - name: Night\n    permissions: [log.view]\n',
    })
    expect(ok.changes).toHaveLength(1)
    expect(ok.status).toMatchObject({ trigger: 'upload', changes: 1 })
    expect((await t.request<ConfigAnswer>('GET', '/config')).content).toContain('Night')
  })
  it('a file above 256 KiB is a bad request', async () => {
    const t = await admin()
    expect((await fail(t.request('POST', '/config/validate', { content: 'x'.repeat(256 * 1024 + 1) }))).code).toBe(
      'bad_request',
    )
  })
  it('retention is saved, validated and locked while the file owns it', async () => {
    const t = await admin()
    expect(await t.request('PUT', '/config/retention', { days: 30 })).toEqual({ retentionDays: 30 })
    expect((await t.request<ConfigAnswer>('GET', '/config')).retentionDays).toBe(30)
    expect(await fail(t.request('PUT', '/config/retention', { days: 4000 }))).toMatchObject({
      code: 'bad_request',
      params: { field: 'days' },
    })
    const f = await admin('flag')
    expect(await fail(f.request('PUT', '/config/retention', { days: 1 }))).toMatchObject({
      status: 409,
      code: 'managed_by_config',
      params: { object: 'setting' },
    })
  })
  it('export builds YAML from what the UI owns, never from what the file owns', async () => {
    const t = await admin()
    await t.request('POST', '/roles', { name: 'Night shift', permissions: ['servers.view', 'log.view'] })
    const { text } = await t.request<{ text: string }>('GET', '/config/export')
    expect(text).toContain('version: 1')
    expect(text).toContain('name: Night shift')
    expect(text).toContain('adopt: true')
    expect(text).toContain('clientSecretFile: secrets/keycloak.secret')
    expect(text).not.toContain('Event moderator')
    expect(text).not.toContain('authentik')
  })
  it('exportYaml quotes what needs it and leaves empty sections out', () => {
    expect(exportYaml({ roles: [], bindings: [], providers: [] }, [])).not.toContain('roles:')
    expect(
      exportYaml(
        { roles: [{ name: 'a: b', permissions: [], requireTwoFactor: true }], bindings: [], providers: [] },
        [],
      ),
    ).toContain('name: "a: b"')
  })
  it('-config mode is read-only, owns two settings and shows the refused file', async () => {
    const t = await admin('flag')
    const c = await t.request<ConfigAnswer>('GET', '/config')
    expect(c.status).toMatchObject({ source: 'flag', readOnly: true, path: '/etc/rcon-commander/config.yaml' })
    expect(c.status.error?.problems).toHaveLength(2)
    expect(c.owned).toEqual(['localLogin', 'identifierRetentionDays'])
    expect((await fail(t.request('PUT', '/config', { content: 'version: 1' }))).code).toBe('config_readonly')
    expect((await t.request<{ status: { source: string } }>('POST', '/config/reload', {})).status.source).toBe('flag')
    const p = await t.request<ProvidersAnswer>('GET', '/providers')
    expect(p.localLoginManaged).toBe(true)
    expect(await fail(t.request('PUT', '/auth/local-login', { enabled: false }))).toMatchObject({
      status: 409,
      code: 'managed_by_config',
      params: { object: 'setting' },
    })
    expect((await (await admin()).request<ProvidersAnswer>('GET', '/providers')).localLoginManaged).toBe(false)
  })
})

describe('mock ownership', () => {
  it('a locked role, binding, provider and server tags answer 409 managed_by_config', async () => {
    const t = await admin()
    const roles = (await t.request<{ roles: Role[] }>('GET', '/roles')).roles
    const r = roles.find((x) => x.managed)!
    expect(r).toMatchObject({ id: 'r_cfg_events', name: 'Event moderator' })
    expect(roles.filter((x) => x.managed)).toHaveLength(1)
    const err = (p: Promise<unknown>) => fail(p).then((e) => [e.status, e.code, e.params?.object])
    expect(await err(t.request('PATCH', `/roles/${r.id}`, { name: 'Other' }))).toEqual([
      409,
      'managed_by_config',
      'role',
    ])
    expect(await err(t.request('PATCH', `/roles/${r.id}`, { requireTwoFactor: true }))).toEqual([
      409,
      'managed_by_config',
      'role',
    ])
    expect(await err(t.request('DELETE', `/roles/${r.id}`))).toEqual([409, 'managed_by_config', 'role'])
    expect(r.bindings.every((b) => b.managed !== undefined)).toBe(true)
    const b = r.bindings.find((x) => x.managed)!
    expect(await err(t.request('DELETE', `/bindings/${b.id}`))).toEqual([409, 'managed_by_config', 'binding'])
    const u = await t.request<{ bindings: { roleId: string; managed?: boolean }[] }>('GET', '/users/u_events')
    expect(u.bindings.find((x) => x.roleId === 'r_cfg_events')?.managed).toBe(true)
    const p = (await t.request<ProvidersAnswer>('GET', '/providers')).providers
    expect(p.filter((x) => x.managed).map((x) => x.id)).toEqual(['authentik'])
    expect(await err(t.request('PATCH', '/providers/authentik', { enabled: true }))).toEqual([
      409,
      'managed_by_config',
      'provider',
    ])
    expect(await err(t.request('DELETE', '/providers/authentik'))).toEqual([409, 'managed_by_config', 'provider'])
    expect(await t.request('POST', '/providers/authentik/test')).toHaveProperty('url') // a test login stays possible
    expect((await t.request<{ id: string }>('PATCH', '/providers/keycloak', { name: 'Keycloak 2' })).id).toBe(
      'keycloak',
    )
    const servers = await t.request<ServerSummary[]>('GET', '/servers')
    const tagged = servers.filter((s) => s.tagsManaged)
    expect(tagged).toHaveLength(1)
    expect(await err(t.request('PATCH', `/servers/${tagged[0]!.id}`, { tags: ['zzz'] }))).toEqual([
      409,
      'managed_by_config',
      'tags',
    ])
    expect(await err(t.request('PATCH', `/servers/${tagged[0]!.id}`, { name: 'Renamed' }))).toEqual([
      undefined,
      'ok',
      undefined,
    ])
  })
})

describe('mock host mode', () => {
  it('a stored upload can be switched to host authority once; a new upload is an upload again; a file from the host cannot', async () => {
    const t = await admin('ui')
    expect((await t.request<ConfigAnswer>('GET', '/config')).status.uploaded).toBe(true)
    const r = await t.request<{ status: { uploaded: boolean } }>('POST', '/config/host-mode', {})
    expect(r.status.uploaded).toBe(false)
    expect(await fail(t.request('POST', '/config/host-mode', {}))).toMatchObject({ code: 'config_not_uploaded' })
    await t.request('PUT', '/config', { content: 'version: 1\n' })
    expect((await t.request<ConfigAnswer>('GET', '/config')).status.uploaded).toBe(true)
    const f = await admin('flag')
    expect((await f.request<ConfigAnswer>('GET', '/config')).status.uploaded).toBe(false)
    expect(await fail(f.request('POST', '/config/host-mode', {}))).toMatchObject({ code: 'config_not_uploaded' })
  })
})
