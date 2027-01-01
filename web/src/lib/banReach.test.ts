// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { useBanReach } from './banReach'
import type { AuthMe, ServerSummary } from '../api'

const server = (id: string, tags: string[] = []) => ({ id, name: id, tags }) as ServerSummary
const me = (ban: AuthMe['ban']) =>
  ({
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
    ban,
  }) as AuthMe

describe('ban reach picker', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('one server: "all our servers" is the default and never reads "this server only"', () => {
    useAuth().me = me({ all: true, tags: [], typed: { all: true, tags: [] } })
    useFleet().upsert(server('only'))
    const br = useBanReach()
    const d = br.defaultChoice()
    expect(d).toEqual({ reach: 'all', tags: [] })
    expect(br.reaches.value).toEqual(['server', 'all'])
    expect(br.count(d)).toBe(1)
    expect(br.hint(d)).toEqual({ key: 'reach.allHint', n: 1 })
    expect(br.fields(d, 'only')).toEqual({ reach: 'all', serverId: undefined, tags: undefined })
    expect(br.hint({ reach: 'server', tags: [] }).key).toBe('players.banScopeOne')
  })

  it('a tag-scoped account gets "all my servers" = its tags, and cannot pick all', () => {
    useAuth().me = me({ all: false, tags: [{ tag: 'eu', servers: 2 }], typed: { all: false, tags: [] } })
    const f = useFleet()
    f.upsert(server('a', ['eu']))
    f.upsert(server('b', ['eu']))
    f.upsert(server('c', ['us']))
    const br = useBanReach()
    expect(br.reaches.value).toEqual(['server', 'tags'])
    const d = br.defaultChoice()
    expect(d).toEqual({ reach: 'tags', tags: ['eu'] })
    expect(br.count(d)).toBe(2)
    expect(br.hint(d)).toEqual({ key: 'reach.tagsHint', n: 2 })
    expect(br.fields(d, 'a')).toEqual({ reach: 'tags', serverId: undefined, tags: ['eu'] })
  })

  it('an account that may ban only here defaults to this server', () => {
    useAuth().me = me({ all: false, tags: [], typed: { all: false, tags: [] } })
    expect(useBanReach().defaultChoice().reach).toBe('server')
  })
})
