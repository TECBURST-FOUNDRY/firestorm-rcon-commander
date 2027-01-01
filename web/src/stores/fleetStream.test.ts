// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useFleet, type Focus } from './fleet'

class FakeES {
  static all: FakeES[] = []
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  closed = false
  listeners = new Map<string, (ev: { data: string }) => void>()
  constructor(public url: string) {
    FakeES.all.push(this)
  }
  addEventListener(name: string, fn: (ev: { data: string }) => void) {
    this.listeners.set(name, fn)
  }
  close() {
    this.closed = true
  }
  emit(name: string, data: unknown) {
    this.listeners.get(name)?.({ data: JSON.stringify(data) })
  }
  static get last() {
    return FakeES.all[FakeES.all.length - 1]!
  }
}
const line = (seq: number) => ({ seq, ts: '2026-01-01T00:00:00Z', kind: 'chat', text: `l${seq}` })
const summary = (id: string, state = 'online') => ({ id, name: id, state, players: 1, tags: [] })
const focusOf = (id: string): Focus & { lines: number[]; resets: number; gone: number } => {
  const f = {
    id,
    lines: [] as number[],
    resets: 0,
    gone: 0,
    onDetail: () => {},
    onLine: (l: { seq: number }) => {
      f.lines.push(l.seq)
    },
    onReset: () => {
      f.resets++
      f.lines.length = 0
    },
    onGone: () => {
      f.gone++
    },
  }
  return f as never
}
const drop = async () => {
  FakeES.last.onerror?.()
  await vi.advanceTimersByTimeAsync(20000)
}

describe('the log of the selected server across a restart (docs/api.md: epoch)', () => {
  let fetchCalls: string[]
  let serverGone: boolean
  beforeEach(() => {
    FakeES.all = []
    fetchCalls = []
    serverGone = false
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeES)
    vi.stubGlobal('document', { visibilityState: 'visible', addEventListener() {}, removeEventListener() {} })
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => {
        fetchCalls.push(url)
        if (url.startsWith('/api/servers/x') && serverGone)
          return new Response(JSON.stringify({ error: { code: 'not_found' } }), { status: 404 })
        if (url === '/api/auth/me') return new Response('{}', { status: 200 })
        return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
      }),
    )
    setActivePinia(createPinia())
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('resumes after the last line with its epoch, and starts over when the server names another epoch', async () => {
    const fleet = useFleet()
    const f = focusOf('x')
    fleet.start()
    fleet.watch(f)
    FakeES.last.emit('epoch', { epoch: 'e1' })
    for (const n of [1, 2, 3, 4, 5]) FakeES.last.emit('line', line(n))
    expect(f.lines).toEqual([1, 2, 3, 4, 5])

    await drop() // the stream broke: it resumes after 5 of the same run
    expect(FakeES.last.url).toContain('server=x')
    expect(FakeES.last.url).toContain('since=5')
    expect(FakeES.last.url).toContain('epoch=e1')

    // the panel was restarted: another run, numbers from 1 again. Before the epoch, 1 to 5 were dropped as repeats.
    FakeES.last.emit('epoch', { epoch: 'e2' })
    FakeES.last.emit('line', line(1))
    FakeES.last.emit('line', line(2))
    expect(f.resets).toBe(1)
    expect(f.lines).toEqual([1, 2])
    FakeES.last.emit('line', line(2)) // still a repeat within the run
    expect(f.lines).toEqual([1, 2])
    fleet.stop()
  })

  it('does not reset when the epoch is the same after a reconnect', async () => {
    const fleet = useFleet()
    const f = focusOf('x')
    fleet.start()
    fleet.watch(f)
    FakeES.last.emit('epoch', { epoch: 'e1' })
    FakeES.last.emit('line', line(1))
    await drop()
    FakeES.last.emit('epoch', { epoch: 'e1' })
    FakeES.last.emit('line', line(2))
    expect(f.resets).toBe(0)
    expect(f.lines).toEqual([1, 2])
    fleet.stop()
  })

  it('a server that was deleted meanwhile: one probe, then the stream goes on without it instead of looping on 404', async () => {
    const fleet = useFleet()
    const f = focusOf('x')
    fleet.start()
    fleet.watch(f)
    FakeES.last.emit('servers', [summary('x'), summary('y')])
    serverGone = true
    await drop()
    expect(fetchCalls).toContain('/api/servers/x')
    expect(f.gone).toBe(1)
    expect(FakeES.last.url).toBe('/api/events')
    expect(fleet.all.map((s) => s.id)).toEqual(['y'])
    fleet.stop()
  })

  it('a `removed` event for the selected server tells it', () => {
    const fleet = useFleet()
    const f = focusOf('x')
    fleet.start()
    fleet.watch(f)
    FakeES.last.emit('removed', { id: 'x' })
    expect(f.gone).toBe(1)
    fleet.stop()
  })
})

describe('an answer that the stream has overtaken', () => {
  beforeEach(() => {
    FakeES.all = []
    vi.stubGlobal('EventSource', FakeES)
    vi.stubGlobal('document', { visibilityState: 'visible', addEventListener() {}, removeEventListener() {} })
    setActivePinia(createPinia())
  })
  afterEach(() => vi.unstubAllGlobals())

  it('does not overwrite what the stream said after the request began', () => {
    const fleet = useFleet()
    fleet.start()
    FakeES.last.emit('servers', [summary('x', 'offline')])
    const mark = fleet.mark() // the save begins ...
    FakeES.last.emit('server', summary('x', 'online')) // ... the stream says the server is online ...
    fleet.upsert(summary('x', 'offline') as never, mark) // ... then the (older) answer of the save comes
    expect(fleet.byId('x')?.state).toBe('online')
    fleet.upsert(summary('x', 'offline') as never) // without a mark it still writes (create)
    expect(fleet.byId('x')?.state).toBe('offline')
    fleet.stop()
  })
  it('writes the answer when the stream said nothing since', () => {
    const fleet = useFleet()
    fleet.start()
    FakeES.last.emit('servers', [summary('x', 'offline')])
    const mark = fleet.mark()
    fleet.upsert(summary('x', 'connecting') as never, mark)
    expect(fleet.byId('x')?.state).toBe('connecting')
    fleet.stop()
  })
})
