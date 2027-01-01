// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, effectScope, nextTick, ref, watch } from 'vue'
import { createMemoryHistory, createRouter, useRoute, type Router } from 'vue-router'
import { useOpenRow, usePagedList, useSearchText, useServerAddress, type Entry } from './tableState'
import { KEY_FORMS, shareable, useQueryWriter } from './urlState'

const stub = { render: () => null }
let router: Router
/** Runs `setup` on the page at `address`, as a component would, but without a DOM. */
async function on<T>(address: string, setup: () => T): Promise<T> {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/list', component: stub },
      { path: '/other', component: stub },
      { path: '/servers/:id/:tab?', component: stub },
    ],
  })
  await router.push(address)
  const app = createSSRApp(stub).use(router)
  return effectScope().run(() => app.runWithContext(setup))!
}
const query = () => router.currentRoute.value.query
const settled = async (ms = 15) => {
  await new Promise((r) => setTimeout(r, ms))
  await nextTick()
}
beforeEach(() => {
  const store = new Map<string, string>()
  vi.stubGlobal('sessionStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => {
      store.set(k, v)
    },
  })
})

describe('the search', () => {
  const search = (address: string, safe?: (t: string) => string) =>
    on(address, () => useSearchText(useQueryWriter(), { wait: 5, safe }))
  it('takes a name with digits from a link, searches for it, and takes it out of the address', async () => {
    const s = await search('/list?q=Nova12')
    expect(s.needle.value).toBe('Nova12')
    await settled()
    expect(query().q).toBeUndefined()
    expect(s.needle.value).toBe('Nova12')
  })
  it('never writes a piece of an identifier while somebody types', async () => {
    const s = await search('/list')
    const seen: string[] = []
    router.afterEach((to) => {
      seen.push(to.fullPath)
    })
    for (const text of ['19', '192.168.1', 'mEFD82363000001A4', 'Dave']) {
      s.q.value = text
      s.onInput()
      await settled(25)
    }
    expect(seen).toEqual(['/list?q=Dave'])
  })
  it('starts another list: first page, nothing open', async () => {
    const s = await search('/list?page=3&open=7&state=all')
    s.q.value = 'Dave'
    s.onInput()
    await settled(25)
    expect(query()).toEqual({ q: 'Dave', state: 'all' })
  })
  it("goes on with the text of the phone's layout, also one that may not stand in the address", async () => {
    const s = await on('/list?q=Dave&page=2', () => useSearchText(useQueryWriter(), { start: 'Nova12' }))
    await settled()
    expect(s.needle.value).toBe('Nova12')
    expect(query()).toEqual({ page: '2' })
  })
  it('does not take another tab or server for a cleared search', async () => {
    const s = await search('/servers/a/history?q=Dave')
    await router.push('/servers/a/chat')
    await settled()
    expect(s.needle.value).toBe('Dave')
    await router.push('/servers/b/history')
    await settled()
    expect(s.needle.value).toBe('Dave')
  })
  describe('of the players, whose table stays for another server', () => {
    const players = (address: string) =>
      on(address, () => {
        return useSearchText(useQueryWriter(), { wait: 5, take: shareable, stays: useServerAddress('', 'players') })
      })
    it('starts anew there, at once, and follows "back"', async () => {
      const s = await players('/servers/a/players?q=Dave')
      s.q.value = 'Kan'
      s.onInput() // still typing
      const texts: string[] = []
      watch(
        () => router.currentRoute.value.path,
        () => {
          texts.push(s.needle.value)
        },
        { flush: 'sync' },
      )
      await router.push('/servers/b/players')
      await settled(25)
      expect([texts, s.q.value, query()]).toEqual([[''], '', {}])
      await router.push('/servers/b/players?q=Kane')
      await settled()
      expect(s.needle.value).toBe('Kane')
      router.back()
      await settled()
      expect(s.needle.value).toBe('')
    })
    it('follows the other address of the same server', async () => {
      const s = await players('/servers/a')
      s.q.value = 'Viper'
      s.onInput()
      await settled(25)
      expect(query()).toEqual({ q: 'Viper' })
      await router.push('/servers/a/players')
      await settled()
      expect(s.needle.value).toBe('')
      s.q.value = 'Viper'
      s.onInput()
      await settled(25)
      expect(query()).toEqual({ q: 'Viper' })
      await router.push('/servers/a/players?q=Reaper')
      await settled()
      expect(s.needle.value).toBe('Reaper')
      router.back()
      await settled()
      expect(s.needle.value).toBe('Viper')
    })
    it('starts anew on another server under any tab: without the right to it, the view shows the players there', async () => {
      const s = await players('/servers/b/chat')
      await router.push('/servers/a')
      await settled()
      s.q.value = 'Viper'
      s.onInput()
      await settled(25)
      router.back()
      await settled()
      expect([s.needle.value, router.currentRoute.value.fullPath]).toEqual(['', '/servers/b/chat'])
      await router.push('/servers/b/chat?q=Kane')
      await settled()
      expect(s.needle.value).toBe('Kane')
    })
    it('touches no address after the table is gone', async () => {
      const scope = effectScope()
      await on('/servers/a/players', () => {
        const route = useRoute(),
          write = useQueryWriter()
        scope.run(() => useSearchText(write, { take: shareable, stays: () => !!route.params.id }))
      })
      watch(
        () => router.currentRoute.value.path,
        () => scope.stop(),
      ) // before the page is drawn, as a component goes
      await router.push('/servers/b/history?q=192.168')
      await settled()
      expect(query()).toEqual({ q: '192.168' })
    })
    it('takes no identifier from an address, and another tab is not a cleared search', async () => {
      const s = await players('/servers/a/players?q=Dave')
      await router.push('/servers/a/chat')
      await settled()
      expect(s.needle.value).toBe('Dave')
      for (const to of ['/servers/a/players?q=192.168', '/servers/b?q=192.168', '/servers/b?q=192.169']) {
        await router.push(to)
        await settled()
        expect([s.needle.value, query()], to).toEqual(['', {}])
      }
    })
  })
  it('puts a text into the address again that "back" took out while somebody typed', async () => {
    const s = await search('/list')
    await router.push('/list?q=Dave')
    await settled()
    s.q.value = 'Dav'
    s.onInput()
    await router.push('/list?page=3&open=7')
    s.q.value = 'Dave'
    s.onInput()
    await settled(25)
    expect([s.needle.value, query()]).toEqual(['Dave', { q: 'Dave' }])
  })
  it('follows "back", and does not take another page for a cleared search', async () => {
    const s = await search('/list?q=Dave')
    await router.push('/list?q=Kane')
    await settled()
    expect(s.needle.value).toBe('Kane')
    router.back()
    await settled()
    expect(s.needle.value).toBe('Dave')
    await router.push('/other')
    await settled()
    expect(s.needle.value).toBe('Dave')
  })
})

describe('a list the server cuts into pages', () => {
  type Answer = { items: number[]; total: number }
  function list(address: string, fetch: (a: { q: string }, p: { limit: number; offset: number }) => Promise<Answer>) {
    const q = ref<string | null>('')
    return on(address, () => ({
      q,
      ...usePagedList({ write: useQueryWriter(), args: () => (q.value === null ? null : { q: q.value }), fetch }),
    }))
  }
  it('only shows the answer to the last question', async () => {
    const answers: ((a: Answer) => void)[] = []
    const l = await list(
      '/list',
      () =>
        new Promise((r) => {
          answers.push(r)
        }),
    )
    l.q.value = 'x'
    await settled()
    answers[1]!({ items: [2], total: 1 })
    await settled()
    answers[0]!({ items: [1], total: 1 })
    await settled()
    expect(l.rows.value).toEqual([2])
  })
  it('keeps the rows when a question fails, and says so', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce({ items: [1], total: 1 })
      .mockRejectedValue(new Error('gone'))
    const l = await list('/list', fetch)
    await settled()
    await l.load()
    expect(l.rows.value).toEqual([1])
    expect(l.error.value).not.toBe('')
  })
  it('tells the pager the page that is shown, not the one on its way or the one that failed', async () => {
    let fail = (_e: Error) => {}
    const fetch = vi
      .fn()
      .mockResolvedValueOnce({ items: [1], total: 80 })
      .mockImplementationOnce(
        () =>
          new Promise((_r, no) => {
            fail = no
          }),
      )
      .mockResolvedValue({ items: [2], total: 80 })
    const l = await list('/list', fetch)
    await settled()
    l.setPage(2)
    await settled()
    expect([query().page, l.busy.value, l.paging.value.page]).toEqual(['2', true, 1])
    fail(new Error('gone'))
    await settled()
    expect([l.busy.value, l.paging.value.page, l.rows.value]).toEqual([false, 1, [1]])
    l.setPage(2)
    await settled() // "next" once more asks again
    expect([l.paging.value.page, l.rows.value]).toEqual([2, [2]])
  })
  it('does nothing any more when the page is gone', async () => {
    const fetch = vi.fn().mockResolvedValue({ items: [], total: 80 })
    const scope = effectScope()
    let l!: { load: () => Promise<void> }
    await on('/list', () => {
      scope.run(() => {
        l = usePagedList({ write: useQueryWriter(), args: () => ({}), fetch })
      })
    })
    await settled()
    scope.stop()
    await router.push('/other?page=7')
    await l.load()
    await settled()
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(query()).toEqual({ page: '7' })
  })
  it('asks nothing while the search may not be sent', async () => {
    const fetch = vi.fn().mockResolvedValue({ items: [], total: 0 })
    const l = await list('/list', fetch)
    await settled()
    expect(l.stale.value).toBe(false)
    l.q.value = null
    await settled()
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(l.stale.value).toBe(true) // the rows are those of the search before
    l.q.value = ''
    await settled()
    expect([fetch.mock.calls.length, l.stale.value]).toEqual([2, false])
  })
  it('does not ask again for an opened row, nor for another page of the app', async () => {
    const fetch = vi.fn().mockResolvedValue({ items: [1], total: 80 })
    await list('/list?page=2', fetch)
    await settled()
    await router.push('/list?page=2&open=5&sel=5')
    await settled()
    await router.push('/other')
    await settled()
    expect(fetch).toHaveBeenCalledTimes(1)
  })
  it('goes to the last page when the list got shorter, and closes what is open on a new page', async () => {
    const fetch = vi.fn((_a: { q: string }, p: { offset: number }) =>
      Promise.resolve({ items: p.offset >= 100 ? [] : [1], total: 80 }),
    )
    const l = await list('/list?page=9', fetch)
    await settled(30)
    expect(query().page).toBe('2')
    await router.push('/list?page=2&open=5')
    l.setPage(1)
    await settled()
    expect(query()).toEqual({})
  })
})

describe('the open row', () => {
  const row = (id: string, began: string): Entry<string> => ({ id, joinedAt: began, of: `${id} of ${began}` })
  const T1 = '2026-01-01T00:00:00Z'
  const T2 = '2026-02-02T00:00:00Z'
  function table(
    address: string,
    rows: Entry<string>[],
    o: { shown?: Entry<string>[]; toPage?: (id: string) => void; key?: string } = {},
  ) {
    const entries = ref(rows)
    const shown = o.shown ? ref(o.shown) : entries
    const scope = ref('@t')
    const focusRow = vi.fn()
    const showRow = vi.fn()
    return on(address, () => ({
      entries,
      shown,
      scope,
      focusRow,
      showRow,
      ...useOpenRow({
        ...o,
        scope,
        entries,
        shown,
        form: KEY_FORMS.number,
        write: useQueryWriter(),
        table: ref({ focusRow, showRow }),
        pane: ref(undefined),
      }),
    }))
  }
  it('stays the row it was opened for: not the one in its place, not a new one with its id', async () => {
    const t = await table('/list', [row('1', T1), row('2', T1)])
    t.open(t.entries.value[0]!, false)
    await settled()
    expect(query().open).toBe('1')
    t.entries.value = [row('2', T1), row('1', T1)]
    expect(t.opened.value?.of).toBe(`1 of ${T1}`)
    t.entries.value = [row('2', T1)]
    expect(t.opened.value).toBeUndefined()
    t.entries.value = [row('1', T2)]
    expect(t.opened.value).toBeUndefined()
  })
  it('gives the focus back to its row, or to the row the keyboard was on when it is gone', async () => {
    const t = await table('/list', [row('1', T1), row('2', T1)])
    t.open(t.entries.value[0]!, false)
    await settled()
    t.close()
    await settled()
    expect(t.focusRow).toHaveBeenLastCalledWith('1')
    expect(query().open).toBeUndefined()
    t.open(t.entries.value[0]!, false)
    await settled()
    t.entries.value = [row('2', T1)]
    t.close()
    expect(t.focusRow).toHaveBeenLastCalledWith(undefined)
  })
  it('brings a row from a link into sight', async () => {
    const t = await table('/list?open=2', [row('1', T1), row('2', T1)])
    await settled(30)
    expect(t.showRow).toHaveBeenCalledWith('2')
  })
  it('goes to the page the row is on first', async () => {
    const rows = [row('1', T1), row('2', T1)]
    const toPage = vi.fn()
    const t = await table('/list?open=2', rows, { shown: [rows[0]!], toPage })
    await settled(30)
    expect(toPage.mock.calls).toEqual([['2']])
    expect(t.showRow).not.toHaveBeenCalled()
    t.shown.value = [rows[1]!]
    await settled(30)
    expect(t.showRow).toHaveBeenCalledWith('2')
  })
  it('leaves the keyboard its row when the open one is on another page or behind a filter', async () => {
    const rows = [row('1', T1), row('2', T1)]
    const t = await table('/list?open=2', rows, { shown: [rows[0]!] })
    await settled(300)
    expect(t.showRow).not.toHaveBeenCalled()
    t.close()
    expect(t.focusRow).toHaveBeenLastCalledWith(undefined)
  })
  it('has its own name in the address, and keeps the name of a row that is gone', async () => {
    const t = await table('/list?open=7', [{ ...row('1', T1), name: 'Dave' }], { key: 'player' })
    t.open(t.entries.value[0]!, false)
    await settled()
    expect(query()).toEqual({ open: '7', player: '1' })
    t.entries.value = []
    expect([t.opened.value, t.name.value]).toEqual([undefined, 'Dave'])
    t.close()
    await settled()
    expect(query()).toEqual({ open: '7' })
  })
  it('takes the same id in another scope for another row', async () => {
    const t = await table('/list?open=1', [row('1', T1)])
    await settled(30)
    t.scope.value = '@other'
    t.entries.value = [row('1', T2)]
    await settled(30)
    expect(t.opened.value?.of).toBe(`1 of ${T2}`)
    expect(t.showRow).toHaveBeenCalledTimes(2)
  })
})
