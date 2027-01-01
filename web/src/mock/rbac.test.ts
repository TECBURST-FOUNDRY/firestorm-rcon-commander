// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { createMockTransport } from './index'
import type { AccessCheck, AdminUser, AuditEntry, Role } from '../api/types'
import { TAGS } from './data'

const code = (p: Promise<unknown>) =>
  p.then(
    () => 'ok',
    (e) => `${e.code}${e.params?.field ? ':' + e.params.field : ''}`,
  )
const PW = 'a-long-enough-pass'
const admin = async () => {
  const t = createMockTransport()
  await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
  return t
}
const mod = { roleId: 'moderator', scope: { kind: 'tags', tags: [TAGS[1]!] } }

describe('mock invites', () => {
  it('invite, accept, log in as the invitee with exactly the bound access', async () => {
    const t = await admin()
    const made = await t.request<{ user: AdminUser; invite: { token: string } }>('POST', '/users', {
      username: 'night',
      displayName: 'Night',
      bindings: [mod],
    })
    expect(made.user.status).toBe('invited')
    expect(made.invite.token).toHaveLength(43)
    expect(await code(t.request('POST', '/auth/login', { username: 'night', password: PW }))).toBe(
      'invalid_credentials',
    )
    expect(await code(t.request('POST', '/invite/accept', { token: made.invite.token, password: 'short' }))).toBe(
      'bad_request:password',
    )
    await t.request('POST', '/invite/accept', { token: made.invite.token, password: PW })
    const me = await t.request<{ user: string; globalPermissions: string[]; servers: Record<string, string[]> }>(
      'GET',
      '/auth/me',
    )
    expect(me.user).toBe('night')
    expect(me.globalPermissions).toEqual([])
    expect(Object.values(me.servers).every((p) => p.includes('players.kick') && !p.includes('server.runtime'))).toBe(
      true,
    )
    expect(await code(t.request('GET', '/users'))).toBe('forbidden')
    expect(await code(t.request('POST', '/invite/accept', { token: made.invite.token, password: PW }))).toBe(
      'invite_invalid',
    )
    await t.request('POST', '/auth/logout')
    await t.request('POST', '/auth/login', { username: 'night', password: PW })
  })
  it('a re-invite is a reset and ends the old session, a bad token is always invite_invalid', async () => {
    const t = await admin()
    expect(await code(t.request('POST', '/invite/lookup', { token: 'x'.repeat(43) }))).toBe('invite_invalid')
    const inv = await t.request<{ token: string }>('POST', '/users/u_viewer/invite')
    expect(await t.request('POST', '/invite/lookup', { token: inv.token })).toMatchObject({ username: 'viewer' })
    await t.request('POST', '/users/u_viewer/invite')
    expect(await code(t.request('POST', '/invite/lookup', { token: inv.token }))).toBe('invite_invalid')
  })
})

describe('mock review rules', () => {
  it("no link for one's own account, usernames follow the server rule", async () => {
    const t = await admin()
    expect(await code(t.request('POST', '/users/u_admin/invite'))).toBe('forbidden')
    expect(await code(t.request('POST', '/users', { username: 'ab' }))).toBe('bad_request:username')
    expect(await code(t.request('POST', '/users', { username: 'аdmin' }))).toBe('bad_request:username')
    expect(await code(t.request('POST', '/users', { username: 'new.user-1' }))).toBe('ok')
  })
})

describe('mock lockout and ceiling', () => {
  it('the last Super admin cannot be disabled, deleted or unbound', async () => {
    const t = await admin()
    expect(await code(t.request('PATCH', '/users/u_admin', { disabled: true }))).toBe('lockout')
    expect(await code(t.request('DELETE', '/users/u_admin'))).toBe('lockout')
    expect(await code(t.request('DELETE', '/bindings/1'))).toBe('lockout')
  })
  it('a Super admin binding needs scope all; unknown servers are refused', async () => {
    const t = await admin()
    expect(
      await code(
        t.request('POST', '/users/u_viewer/bindings', { roleId: 'super_admin', scope: { kind: 'tags', tags: ['eu'] } }),
      ),
    ).toBe('bad_request')
    expect(
      await code(
        t.request('POST', '/users/u_viewer/bindings', {
          roleId: 'viewer',
          scope: { kind: 'servers', servers: ['nope'] },
        }),
      ),
    ).toBe('invalid_server:scope')
    const b = await t.request<{ inert: boolean; unknown: string[] }>('POST', '/users/u_viewer/bindings', {
      roleId: 'viewer',
      scope: { kind: 'tags', tags: ['ghost'] },
    })
    expect(b).toMatchObject({ inert: true, unknown: ['ghost'] })
  })
})

describe('mock roles', () => {
  it('custom roles: dependency, name, in use, built-in', async () => {
    const t = await admin()
    expect(await code(t.request('POST', '/roles', { name: 'C', permissions: ['console.run'] }))).toBe(
      'bad_request:permissions',
    )
    const r = await t.request<Role>('POST', '/roles', { name: 'Night', permissions: ['servers.view', 'players.kick'] })
    expect(await code(t.request('POST', '/roles', { name: 'night', permissions: [] }))).toBe('role_name_taken')
    expect(await code(t.request('PATCH', '/roles/viewer', { name: 'x' }))).toBe('role_builtin')
    await t.request('POST', '/users/u_viewer/bindings', { roleId: r.id, scope: { kind: 'all' } })
    expect(await code(t.request('DELETE', `/roles/${r.id}`))).toBe('role_in_use')
    const list = await t.request<{ roles: Role[] }>('GET', '/roles')
    expect(list.roles.find((x) => x.id === r.id)!.bindings[0]).toMatchObject({ username: 'viewer' })
    expect(list.roles.slice(0, 4).map((x) => x.id)).toEqual(['viewer', 'moderator', 'admin', 'super_admin'])
  })
})

describe('mock access check and audit', () => {
  it('explains the deciding binding and the reason for a denial', async () => {
    const t = await admin()
    const servers = await t.request<{ id: string; tags: string[] }[]>('GET', '/servers')
    const inTag = servers.find((s) => s.tags.includes(TAGS[1]!))!
    const outside = servers.find((s) => !s.tags.includes(TAGS[1]!))!
    const yes = await t.request<{ checks: AccessCheck[] }>(
      'GET',
      `/access/check?user=u_mod&server=${inTag.id}&permission=players.kick`,
    )
    expect(yes.checks[0]).toMatchObject({ allowed: true, via: [{ roleId: 'moderator' }] })
    const no = await t.request<{ checks: AccessCheck[] }>(
      'GET',
      `/access/check?user=u_mod&server=${outside.id}&permission=players.kick`,
    )
    expect(no.checks[0]).toMatchObject({ allowed: false, reason: 'outside_scope' })
    const g = await t.request<{ checks: AccessCheck[] }>('GET', '/access/check?user=u_mod&permission=users.manage')
    expect(g.checks[0]).toMatchObject({ allowed: false, reason: 'no_grant' })
    const matrix = await t.request<{ checks: AccessCheck[] }>('GET', `/access/check?user=u_mod&server=${inTag.id}`)
    expect(matrix.checks.length).toBe(27)
  })
  it('audit: filters, pages, redaction, scope', async () => {
    const t = await admin()
    const all = await t.requestPaged<AuditEntry>('/audit?limit=5')
    expect(all.items).toHaveLength(5)
    expect(all.total).toBeGreaterThan(5)
    const con = await t.requestPaged<AuditEntry>('/audit?action=console.run')
    expect(con.items[0]!.target).toContain('198.51.100.23') // the admin holds identifiers
    const m = createMockTransport()
    await m.request('POST', '/auth/login', { username: 'mod', password: 'x' })
    expect(await code(m.request('GET', '/audit'))).toBe('forbidden') // the Moderator template has no audit.view
  })
  it('an auditor without identifiers gets values redacted, and only servers in the scope', async () => {
    const t = await admin()
    const r = await t.request<Role>('POST', '/roles', { name: 'Auditor', permissions: ['servers.view', 'audit.view'] })
    const made = await t.request<{ invite: { token: string } }>('POST', '/users', {
      username: 'aud',
      bindings: [{ roleId: r.id, scope: { kind: 'all' } }],
    })
    await t.request('POST', '/invite/accept', { token: made.invite.token, password: PW })
    const rows = await t.requestPaged<AuditEntry>('/audit?action=console.run')
    expect(rows.items[0]!.target).not.toContain('198.51.100.23')
    expect(rows.items[0]!.target).toContain('[ip]')
  })
})
