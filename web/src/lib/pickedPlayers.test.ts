// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import { NOTHING, selectionOf, toggleRow } from './dataTable'
import { KEY_FORMS } from './urlState'
import { ONE_FOR_ALL, rememberOpened, samePerson, useOpenPlayer, usePickedPlayers, type Person } from './pickedPlayers'

const at = (s: number) => new Date(Date.UTC(2026, 0, 1, 12, 0, 0) + s * 1000).toISOString()
const ann: Person = { id: '1', name: 'Ann', joinedAt: at(0) }
const bob: Person = { id: '2', name: 'Bob', joinedAt: at(60) }
const stranger: Person = { id: '1', name: 'Zed', joinedAt: at(500) }

let store: Map<string, string>
beforeEach(() => {
  store = new Map()
  vi.stubGlobal('sessionStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => {
      store.set(k, v)
    },
  })
})

/** A page with its address: `write` replaces the entry one is on, as the page does. */
function page(address = '', list: Person[] = [ann, bob], server = 'srv') {
  const sel = ref(address)
  const players = ref(list)
  const complete = ref(true)
  const srv = ref(server)
  const scope = effectScope()
  const picked = scope.run(() =>
    usePickedPlayers({
      server: srv,
      players,
      complete,
      address: () => sel.value,
      write: (v) => {
        sel.value = v ?? ''
      },
    }),
  )!
  const ids = () => [...picked.selection.value.ids]
  const targets = () => players.value.filter(picked.isPicked).map((p) => p.name)
  return { sel, players, complete, srv, ...picked, ids, targets, leave: () => scope.stop() }
}

describe('the same person', () => {
  it('has the same name and joined within a second', () => {
    expect(samePerson(ann, { name: ' ann', joinedAt: at(1) })).toBe(true)
    expect(samePerson(ann, { name: 'Ann', joinedAt: at(2) })).toBe(false)
    expect(samePerson(ann, { name: 'Zed', joinedAt: at(0) })).toBe(false)
  })
  it('may get the time of joining later, but then the name has to be known', () => {
    expect(samePerson({ name: 'Ann', joinedAt: null }, ann)).toBe(true)
    expect(samePerson({ joinedAt: at(0) }, { name: 'Ann', joinedAt: null })).toBe(false)
    expect(samePerson({}, ann)).toBe(false)
  })
})

describe('selection', () => {
  it('stays cleared when "back" returns to an address with somebody in it', async () => {
    const p = page()
    p.set(toggleRow(p.selection.value, '1'))
    expect(p.sel.value).toBe('1')
    p.set(NOTHING)
    p.sel.value = '1' // back
    await nextTick()
    await nextTick()
    expect(p.ids()).toEqual([])
    expect(p.sel.value).toBe('') // the address follows
  })
  it('does not go to the stranger who got the number, by "back" neither', async () => {
    const p = page()
    p.set(toggleRow(p.selection.value, '1'))
    p.players.value = [bob, stranger]
    expect(p.targets()).toEqual([]) // at once, before anything else runs
    await nextTick()
    expect(p.ids()).toEqual([])
    p.sel.value = '1'
    await nextTick()
    await nextTick()
    expect(p.targets()).toEqual([])
    expect(p.sel.value).toBe('')
  })
  it('knows who was ticked while the stream was reconnecting', async () => {
    const p = page()
    p.complete.value = false
    p.set(toggleRow(p.selection.value, '1'))
    expect(p.targets()).toEqual(['Ann'])
    p.players.value = [bob, stranger]
    p.complete.value = true
    await nextTick()
    expect(p.ids()).toEqual([])
  })
  it('keeps who is missing only while the list is not live', async () => {
    const p = page()
    p.set(selectionOf(['1', '2'], '1'))
    p.complete.value = false
    p.players.value = []
    await nextTick()
    expect(p.ids()).toEqual(['1', '2'])
    p.players.value = [bob]
    p.complete.value = true
    await nextTick()
    expect(p.ids()).toEqual(['2'])
    expect(p.selection.value.anchor).toBeNull()
  })
  it('keeps a player whose time of joining comes later or moves by a second', async () => {
    const p = page('', [{ ...ann, joinedAt: null }])
    p.set(selectionOf(['1']))
    p.players.value = [ann]
    await nextTick()
    p.players.value = [{ ...ann, joinedAt: at(1) }]
    await nextTick()
    expect(p.targets()).toEqual(['Ann'])
    p.players.value = [{ ...ann, joinedAt: at(2) }] // steps do not add up
    await nextTick()
    expect(p.ids()).toEqual([])
  })
  it('comes back after a reload, but only for the same people', async () => {
    const p = page()
    p.set(selectionOf(['1', '2']))
    p.leave()
    const again = page('1,2', [])
    again.players.value = [stranger, bob]
    await nextTick()
    expect(again.targets()).toEqual(['Bob'])
    expect(again.sel.value).toBe('2')
  })
  it('takes nobody from a bare number in a link', () => {
    const p = page('1,2')
    expect(p.ids()).toEqual([])
    expect(p.sel.value).toBe('')
  })
  it('belongs to one server', async () => {
    const p = page()
    p.set(selectionOf(['1']))
    p.sel.value = ''
    p.srv.value = 'other'
    await nextTick()
    expect(p.ids()).toEqual([])
    p.sel.value = '1'
    p.srv.value = 'srv'
    expect(p.targets()).toEqual(['Ann'])
  })
  it('writes no name and no identifier into the tab', () => {
    const p = page('', [{ ...ann, ip: '198.18.0.1', hwid: 'mEFD82363000001A4' } as Person])
    p.set(selectionOf(['1']))
    expect(JSON.parse(store.get('panel.picked.srv')!)).toEqual({ sel: { 1: at(0) } })
  })
})

describe('the open player', () => {
  const opened = (id: string, list: Person[]) => {
    const open = ref(id)
    const players = ref(list)
    const srv = ref('srv')
    return { open, players, srv, ...effectScope().run(() => useOpenPlayer({ server: srv, players, id: open }))! }
  }
  it('is not the next one with the number, after closing and "back" neither', async () => {
    const o = opened('1', [ann, bob])
    expect(o.player.value?.name).toBe('Ann')
    o.open.value = ''
    o.players.value = [stranger, bob]
    await nextTick()
    o.open.value = '1'
    expect(o.player.value).toBeUndefined()
    expect(o.name.value).toBe('Ann')
    o.choose(stranger) // a click on the row means the one in it
    expect(o.player.value?.name).toBe('Zed')
  })
  it('is not the next one after a reload', () => {
    opened('1', [ann])
    expect(opened('1', [stranger]).player.value).toBeUndefined()
    expect(opened('1', [ann]).player.value?.name).toBe('Ann')
  })
  it('is the one the chat means, whoever had the number before', () => {
    opened('1', [ann])
    rememberOpened('srv', stranger)
    expect(opened('1', [stranger]).player.value?.name).toBe('Zed')
  })
  it('without a time of joining is nobody after a reload, but known to the chat', () => {
    const late = { ...ann, joinedAt: null }
    opened('1', [late])
    expect(opened('1', [stranger]).player.value).toBeUndefined()
    expect(opened('1', [{ ...stranger, joinedAt: null }]).player.value).toBeUndefined()
    rememberOpened('srv', late)
    expect(opened('1', [late]).player.value?.name).toBe('Ann')
  })
  it('is the one in the menu, though the number is somebody else by now', () => {
    const o = opened('', [stranger])
    o.choose(ann)
    o.open.value = '1'
    expect(o.player.value).toBeUndefined()
    expect(o.name.value).toBe('Ann')
  })
})

describe('rows with an id of their own', () => {
  const server = (id: string): Person => ({ id, joinedAt: ONE_FOR_ALL })
  function fleet(address: string, list: Person[]) {
    const sel = ref(address)
    const players = ref(list)
    const p = effectScope().run(() =>
      usePickedPlayers({
        server: ref('@fleet'),
        players,
        complete: ref(true),
        address: () => sel.value,
        write: (v) => {
          sel.value = v ?? ''
        },
        form: KEY_FORMS.server,
      }),
    )!
    return { sel, players, ...p }
  }
  it('are selected by their id, kept over a reload, and by no link from elsewhere', () => {
    const f = fleet('', [server('eu-1'), server('eu-2')])
    f.set(toggleRow(NOTHING, 'eu-2'))
    expect(f.sel.value).toBe('eu-2')
    expect([...fleet('eu-1,eu-2', [server('eu-1'), server('eu-2')]).selection.value.ids]).toEqual(['eu-2'])
  })
  it('leave the selection when they leave the list', async () => {
    const f = fleet('', [server('eu-1'), server('eu-2')])
    f.set(selectionOf(['eu-1', 'eu-2']))
    f.players.value = [server('eu-1')]
    await nextTick()
    expect([...f.selection.value.ids]).toEqual(['eu-1'])
    expect(f.sel.value).toBe('eu-1')
  })
})
