// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAuth } from './auth'
import { ApiError, setTransport } from '../api'
import type { AuthMe, Transport } from '../api'
import { useToasts } from './toast'
import { i18n } from '../i18n'

const me = (over: Partial<AuthMe>): AuthMe => ({
  user: 'u',
  userId: 'u',
  displayName: 'u',
  initialPassword: false,
  globalPermissions: [],
  allPermissions: [],
  servers: {},
  provider: 'local',
  waiting: false,
  stage: 'full',
  twoFactor: false,
  twoFactorRequired: false,
  breakGlass: false,
  token: false,
  ban: { all: false, tags: [], typed: { all: false, tags: [] } },
  ...over,
})

describe('auth store permission checks', () => {
  beforeEach(() => setActivePinia(createPinia()))
  it('canEverywhere follows the scope-all grants, canAny any server (create form of a server, m4)', () => {
    const a = useAuth()
    a.me = me({ servers: { eu1: ['server.update'] } })
    expect(a.canAny('server.update')).toBe(true)
    expect(a.canEverywhere('server.update')).toBe(false)
    a.me = me({ servers: { eu1: ['server.update'] }, allPermissions: ['server.update'] })
    expect(a.canEverywhere('server.update')).toBe(true)
  })
})

describe('auth store logout', () => {
  beforeEach(() => setActivePinia(createPinia()))
  const withLogout = (impl: () => Promise<unknown>) => {
    setTransport({
      request: impl,
      requestPaged: async () => ({ items: [], total: 0 }),
      stream: () => ({ close() {} }),
    } as unknown as Transport)
    const a = useAuth()
    a.me = me({})
    return a
  }
  it('ends the session on 204 and on 401', async () => {
    for (const impl of [
      async () => undefined,
      async () => {
        throw new ApiError(401, 'unauthorized')
      },
    ]) {
      const a = withLogout(impl)
      expect(await a.logout()).toBe(true)
      expect(a.me).toBeNull()
    }
  })
  it('stays signed in, and says so, on a network error or a 503', async () => {
    for (const e of [
      new ApiError(0, 'network'),
      new ApiError(503, 'internal'),
      new ApiError(500, 'unknown'),
      new TypeError('x'),
    ]) {
      const a = withLogout(async () => {
        throw e
      })
      const toasts = useToasts()
      toasts.items = []
      expect(await a.logout()).toBe(false)
      expect(a.me).not.toBeNull()
      expect(toasts.items.map((t) => t.kind)).toEqual(['error'])
      expect(toasts.items[0].text).toBe(i18n.global.t('menu.logoutFailed'))
    }
  })
})

describe('auth store first answer', () => {
  beforeEach(() => setActivePinia(createPinia()))
  const meWith = (impl: () => Promise<unknown>) =>
    setTransport({
      request: impl,
      requestPaged: async () => ({ items: [], total: 0 }),
      stream: () => ({ close() {} }),
    } as unknown as Transport)
  it('is checked after a session or a 401, and only then', async () => {
    meWith(async () => me({}))
    const a = useAuth()
    await a.load()
    expect(a.checked).toBe(true)
    expect(a.me?.user).toBe('u')
    expect(a.loadFailed).toBe(false)
    setActivePinia(createPinia())
    meWith(async () => {
      throw new ApiError(401, 'unauthorized')
    })
    const b = useAuth()
    await b.load()
    expect(b.checked).toBe(true)
    expect(b.me).toBeNull()
    expect(b.loadFailed).toBe(false)
  })
  it('stays unchecked and says the first answer is missing on a network error or a 5xx, then recovers', async () => {
    for (const e of [
      new ApiError(0, 'network'),
      new ApiError(503, 'internal'),
      new ApiError(500, 'unknown'),
      new TypeError('x'),
    ]) {
      setActivePinia(createPinia())
      meWith(async () => {
        throw e
      })
      const a = useAuth()
      await expect(a.load()).rejects.toBe(e)
      expect(a.checked).toBe(false)
      expect(a.loadFailed).toBe(true)
      meWith(async () => me({}))
      await a.load()
      expect(a.checked).toBe(true)
      expect(a.loadFailed).toBe(false)
    }
  })
  it('a failure after the first answer does not turn the page into the error page', async () => {
    meWith(async () => me({}))
    const a = useAuth()
    await a.load()
    meWith(async () => {
      throw new ApiError(503, 'internal')
    })
    await expect(a.load()).rejects.toBeInstanceOf(ApiError)
    expect(a.loadFailed).toBe(false)
    expect(a.checked).toBe(true)
  })
})
