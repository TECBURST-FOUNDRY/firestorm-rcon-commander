// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createSSRApp, defineComponent, h } from 'vue'
import {
  fmtKeys,
  fmtSort,
  KEY_FORMS,
  parseKey,
  parseKeys,
  parseSort,
  patched,
  samePage,
  shareable,
  useQueryWriter,
} from './urlState'

describe('values', () => {
  it('reads a sort and refuses what it does not know', () => {
    const keys = ['name', 'score'] as const
    expect(parseSort('score.desc', keys)).toEqual({ key: 'score', dir: 'desc' })
    expect(parseSort(fmtSort({ key: 'name', dir: 'asc' }), keys)).toEqual({ key: 'name', dir: 'asc' })
    for (const bad of [undefined, '', 'score', 'ip.asc', 'score.up', 'score.asc.x', null])
      expect(parseSort(bad, keys)).toBeNull()
  })
  it('reads and writes row keys', () => {
    expect(parseKeys('101,104,101')).toEqual(['101', '104'])
    expect(fmtKeys(new Set(['101', '104']))).toBe('101,104')
    expect(parseKey(['7', '8'])).toBe('7')
  })
  it('reads the ids of servers and accounts only where they belong', () => {
    expect(parseKeys('eu-1,US 2,us-3', KEY_FORMS.server)).toEqual(['eu-1', 'us-3'])
    expect(parseKey('u_0a1b', KEY_FORMS.user)).toBe('u_0a1b')
    expect(parseKey('0a1b', KEY_FORMS.user)).toBe('')
  })
  it('writes no selection at all rather than an address no proxy takes', () => {
    const ids = Array.from({ length: 150 }, (_, i) => `a-server-with-quite-a-long-name-${i}`)
    expect(fmtKeys(ids, KEY_FORMS.server)).toBe('')
    expect(fmtKeys(ids.slice(0, 100), KEY_FORMS.server).split(',')).toHaveLength(100)
  })
  it('takes an empty value out and leaves the other keys', () =>
    expect(patched({ a: '1', b: '2' }, { a: '', c: '3' })).toEqual({ b: '2', c: '3' }))
})

describe('no identifier in the address', () => {
  const ids = [
    '192.168.1.20',
    '2001:db8::1',
    'mEFD82363000001A4',
    'a076c4156-3071',
    '123e4567-e89b-12d3-a456-426614174000',
    '0x0110000100ABCDEF',
    '76561198000000001',
  ]
  it('keeps a whole identifier out, as a search and as a row key', () => {
    for (const x of ids) {
      expect(shareable(x), x).toBe('')
      expect(parseKey(x), x).toBe('')
      expect(fmtKeys([x]), x).toBe('')
    }
  })
  it('takes no SteamID for the number of a ban, a visit or an audit entry', () => {
    expect(parseKey('1723169437', KEY_FORMS.number)).toBe('1723169437')
    for (const x of ids) expect(parseKey(x, KEY_FORMS.number), x).toBe('')
  })
  it('keeps a part of one out', () => {
    for (const x of [
      '192',
      '192.168.',
      '10.0',
      '2001:db8',
      '2001:db8:',
      'fe80',
      '::',
      'mEFD8',
      'EFAB',
      'm',
      'a076c',
      'c4156-3071',
      '0x01',
      '76561',
      '7',
      'ip 192.168.1',
      'Dave EFD',
      '١٩٢',
    ])
      expect(shareable(x), x).toBe('')
  })
  it('keeps names in that cannot be one', () => {
    for (const x of ['Dave', 'xX_Tank_Xx', 'GDI-Nod', '[TB] Kane', 'Łukasz', '田中']) expect(shareable(x), x).toBe(x)
  })
})

describe('writing', () => {
  const page = { render: () => null }
  let router: ReturnType<typeof createRouter>
  let write: ReturnType<typeof useQueryWriter>
  beforeEach(async () => {
    router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/a', component: page },
        { path: '/b', component: page },
      ],
    })
    await router.push('/a?keep=1')
    const { renderToString } = await import('vue/server-renderer')
    await renderToString(
      createSSRApp(
        defineComponent({
          setup() {
            write = useQueryWriter()
            return () => h('i')
          },
        }),
      ).use(router),
    )
  })
  const settled = () => vi.waitFor(() => new Promise((r) => setTimeout(r, 5)))
  it('makes one step of the changes of one moment', async () => {
    const push = vi.spyOn(router, 'push')
    const replace = vi.spyOn(router, 'replace')
    write({ sort: 'name.asc' })
    write({ page: undefined })
    write({ player: '7' }, { push: true })
    await settled()
    expect(router.currentRoute.value.query).toEqual({ keep: '1', sort: 'name.asc', player: '7' })
    expect(push).toHaveBeenCalledTimes(1)
    expect(replace).not.toHaveBeenCalled()
  })
  it('goes back to the state before a step', async () => {
    write({ player: '7' }, { push: true })
    await settled()
    write({ player: '8' }, { push: true })
    await settled()
    router.back()
    await settled()
    expect(router.currentRoute.value.query.player).toBe('7')
  })
  it('adds nothing when nothing changes', async () => {
    const push = vi.spyOn(router, 'push')
    write({ keep: '1' }, { push: true })
    await settled()
    expect(push).not.toHaveBeenCalled()
  })
  it('writes nothing onto another page', async () => {
    write({ player: '7' })
    await router.push('/b')
    await settled()
    expect(router.currentRoute.value.fullPath).toBe('/b')
  })
  it('does not hold up the way to a page that is still loading', async () => {
    router.addRoute({ path: '/slow', component: () => new Promise((r) => setTimeout(() => r(page), 30)) as never })
    const going = router.push('/slow')
    await settled()
    write({ player: '7' })
    await going
    await settled()
    expect(router.currentRoute.value.fullPath).toBe('/slow')
  })
})

describe('samePage', () => {
  it('is only a change of the query, never the first navigation', () => {
    expect(samePage({ path: '/servers/a/players' }, { path: '/servers/a/players', matched: [{}] })).toBe(true)
    expect(samePage({ path: '/servers/b/players' }, { path: '/servers/a/players', matched: [{}] })).toBe(false)
    expect(samePage({ path: '/' }, { path: '/', matched: [] })).toBe(false)
  })
})
