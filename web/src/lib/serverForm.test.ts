// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { reactive } from 'vue'
import { formLocks, serverChanges, takeBaseline, type FormRights } from './serverForm'
import type { ServerConfig, ServerInput } from '../api'

const cfg = (o: Partial<ServerConfig> = {}): ServerConfig => ({ name: 'Home', host: 'a.example', rconPort: 7777, gamePort: null, passwordSet: true, runtime: 'none', unit: '', userUnit: false, updateCommand: '', updateCommandSet: false, autoUpdateWhenEmpty: false, tags: [], ...o } as ServerConfig)
const input = (c: ServerConfig, o: Partial<ServerInput> = {}): ServerInput => ({ name: c.name, host: c.host, rconPort: c.rconPort, gamePort: c.gamePort, runtime: c.runtime, unit: c.unit, userUnit: c.userUnit, updateCommand: c.updateCommand, autoUpdateWhenEmpty: c.autoUpdateWhenEmpty, tags: c.tags, ...o }) as ServerInput
const all: FormRights = { connection: true, updateCommand: true, tags: true, settings: true, updateHere: true, updateEverywhere: true }

describe('takeBaseline', () => {
  it('keeps the values of the moment, whatever the live object does afterwards (somebody else saves)', () => {
    const live = reactive(cfg({ name: 'Home', tags: ['eu'] }))
    const base = takeBaseline(live)!
    live.name = 'Renamed by somebody else'; live.tags.push('ranked')
    expect(base.name).toBe('Home')
    expect(base.tags).toEqual(['eu'])
  })
  it('sends only the own change, so the other person\'s change is not reverted', () => {
    const live = reactive(cfg({ name: 'Home' }))
    const base = takeBaseline(live)!
    const lock = formLocks(true, all)
    const mine = input(base, { gamePort: 7778 }) // the form shows the old name and I changed only the game port
    live.name = 'Renamed by somebody else'
    // against the live values the old name would count as my change and be sent back; against the baseline it is not
    expect(serverChanges(live, mine, lock)).toEqual({ name: 'Home', gamePort: 7778 })
    expect(serverChanges(base, mine, lock)).toEqual({ gamePort: 7778 })
  })
})

describe('formLocks', () => {
  it('adding: the runtime, update command, tags and automatic update are off without the permissions', () => {
    const none: FormRights = { connection: false, updateCommand: false, tags: false, settings: false, updateHere: false, updateEverywhere: false }
    expect(formLocks(false, none)).toEqual({ conn: false, runtime: true, cmd: true, tags: true, settings: false, update: true })
    expect(formLocks(false, { ...none, updateHere: true }).update).toBe(true) // on one server is not on every server
    expect(formLocks(false, all)).toEqual({ conn: false, runtime: false, cmd: false, tags: false, settings: false, update: false })
  })
  it('editing: no connection right locks host, port and password too', () => {
    const l = formLocks(true, { ...all, connection: false, settings: false }, true)
    expect(l).toMatchObject({ conn: true, runtime: true, settings: true, tags: true })
  })
  it('a locked field is never sent', () => {
    const c = cfg()
    const l = formLocks(true, { ...all, connection: false, tags: false })
    const body = serverChanges(c, input(c, { host: 'b.example', runtime: 'systemd', tags: ['x'], updateCommand: 'run' }), l)
    expect(body).toEqual({ updateCommand: 'run' })
  })
})
