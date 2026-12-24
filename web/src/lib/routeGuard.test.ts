// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { AuthMe } from '../api'
import { PERM, useAuth } from '../stores/auth'
import { useNav } from './nav'
import { accessRedirect, RETENTION_PERMS } from './routeGuard'

const me = (globalPermissions: string[], over: Partial<AuthMe> = {}): AuthMe => ({ user: 'u', userId: 'u', displayName: 'u', initialPassword: false, globalPermissions, allPermissions: globalPermissions, servers: {}, provider: 'local', waiting: false, stage: 'full', twoFactor: true, twoFactorRequired: false, breakGlass: false, token: false, chatModeration: false, ban: { all: false, tags: [], typed: { all: false, tags: [] } }, ...over })
const retention = { anyGlobal: RETENTION_PERMS }

describe('the privacy page (/retention)', () => {
  beforeEach(() => setActivePinia(createPinia()))
  it('opens with players.erase alone, without auth.manage', () => {
    const a = useAuth(); a.me = me([PERM.erase])
    expect(accessRedirect(retention, a)).toBeUndefined()
    expect(useNav().admin.value.map((n) => n.to)).toContain('/retention')
  })
  it('opens with auth.manage alone', () => {
    const a = useAuth(); a.me = me([PERM.authManage])
    expect(accessRedirect(retention, a)).toBeUndefined()
  })
  it('is not there for an account with neither', () => {
    const a = useAuth(); a.me = me([PERM.usersManage])
    expect(accessRedirect(retention, a)).toBe('/')
    expect(useNav().admin.value.map((n) => n.to)).not.toContain('/retention')
  })
})

describe('the other pages of the chat moderation', () => {
  beforeEach(() => setActivePinia(createPinia()))
  it('settings need settings.manage', () => {
    const a = useAuth(); a.me = me([PERM.erase])
    expect(accessRedirect({ global: PERM.settingsManage }, a)).toBe('/')
    a.me = me([PERM.settingsManage])
    expect(accessRedirect({ global: PERM.settingsManage }, a)).toBeUndefined()
  })
  it('the review page needs the feature and chat.review on a server', () => {
    const a = useAuth()
    a.me = me([], { servers: { s1: [PERM.chatReview] }, chatModeration: false })
    expect(accessRedirect({ chatReview: true }, a)).toBe('/')
    a.me = me([], { servers: { s1: [PERM.chatReview] }, chatModeration: true })
    expect(accessRedirect({ chatReview: true }, a)).toBeUndefined()
    a.me = me([], { servers: {}, chatModeration: true })
    expect(accessRedirect({ chatReview: true }, a)).toBe('/')
  })
})
