// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const me = vi.fn()
vi.mock('../api', () => ({
  api: { me: () => me() },
  onUnauthorized: () => {},
  ApiError: class extends Error {
    status = 0
  },
}))
vi.mock('../lib/sessionData', () => ({ clearSessionData: () => {} }))
const { useAuth } = await import('./auth')

const account = (servers: Record<string, string[]>) => ({
  user: 'admin',
  servers,
  globalPermissions: [],
  allPermissions: [],
})

describe('rights on a server that was added while the page is open', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    me.mockReset()
  })

  it('asks for the account again and then knows them', async () => {
    const auth = useAuth()
    me.mockResolvedValueOnce(account({})).mockResolvedValueOnce(account({ s1: ['log.view'] }))
    await auth.load()
    expect(auth.can('log.view', 's1')).toBe(false)
    await auth.ensureServers(['s1'])
    expect(auth.can('log.view', 's1')).toBe(true)
    await auth.ensureServers(['s1'])
    expect(me).toHaveBeenCalledTimes(2)
  })
  it('asks once for a server that stays unknown, and again after a failure', async () => {
    const auth = useAuth()
    me.mockResolvedValue(account({}))
    await auth.load()
    await auth.ensureServers(['s1'])
    await auth.ensureServers(['s1'])
    expect(me).toHaveBeenCalledTimes(2)
    me.mockRejectedValueOnce(new Error('offline'))
    await auth.ensureServers(['s2'])
    await auth.ensureServers(['s2'])
    expect(me).toHaveBeenCalledTimes(4)
  })
  it('asks nothing while nobody is logged in', async () => {
    await useAuth().ensureServers(['s1'])
    expect(me).not.toHaveBeenCalled()
  })
})
