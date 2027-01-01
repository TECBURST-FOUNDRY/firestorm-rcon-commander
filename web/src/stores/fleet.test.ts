// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AWAY_RECONNECT_MS, HIDDEN_CLOSE_MS, useFleet } from './fleet'

/** An EventSource that records what the page opens and closes. */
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
  static get open() {
    return FakeES.all.filter((e) => !e.closed)
  }
}

/** A document that only knows its visibility and who listens for it. */
function fakeDocument() {
  const fns = new Set<() => void>()
  const doc = {
    visibilityState: 'visible' as 'visible' | 'hidden',
    addEventListener: (_: string, fn: () => void) => {
      fns.add(fn)
    },
    removeEventListener: (_: string, fn: () => void) => {
      fns.delete(fn)
    },
    set(v: 'visible' | 'hidden') {
      doc.visibilityState = v
      fns.forEach((f) => f())
    },
    listeners: () => fns.size,
  }
  return doc
}

const summary = (id: string) => ({ id, name: id, state: 'online', players: 1, tags: [] })

describe('the page and its event stream', () => {
  let doc: ReturnType<typeof fakeDocument>
  beforeEach(() => {
    FakeES.all = []
    doc = fakeDocument()
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeES)
    vi.stubGlobal('document', doc)
    setActivePinia(createPinia())
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('holds one stream while visible and none while hidden, and loads fresh data when it returns', () => {
    const fleet = useFleet()
    fleet.start()
    expect(FakeES.open).toHaveLength(1)
    FakeES.open[0].emit('servers', [summary('a')])
    expect(fleet.all.map((s) => s.id)).toEqual(['a'])

    doc.set('hidden')
    expect(FakeES.open).toHaveLength(1) // not at once: a short switch of tabs costs nothing
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS + 1)
    expect(FakeES.open).toHaveLength(0)

    doc.set('visible')
    expect(FakeES.open).toHaveLength(1) // a new connection, and its first event is the whole list
    FakeES.open[0].emit('servers', [summary('a'), summary('b')])
    expect(fleet.all.map((s) => s.id)).toEqual(['a', 'b'])
    fleet.stop()
  })

  it('keeps the stream when the page is hidden only for a moment', () => {
    const fleet = useFleet()
    fleet.start()
    doc.set('hidden')
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS - 100)
    doc.set('visible')
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS * 3)
    expect(FakeES.all).toHaveLength(1)
    expect(FakeES.open).toHaveLength(1)
    fleet.stop()
  })

  it('opens the stream again after a long time away even if no timer ran (a phone that slept)', () => {
    const fleet = useFleet()
    fleet.start()
    doc.set('hidden')
    vi.setSystemTime(Date.now() + AWAY_RECONNECT_MS * 10) // the timers did not run while the phone slept
    doc.set('visible')
    expect(FakeES.all).toHaveLength(2)
    expect(FakeES.all[0].closed).toBe(true)
    expect(FakeES.open).toHaveLength(1)
    fleet.stop()
  })

  it('goes on in the log after the last line it has seen', () => {
    const fleet = useFleet()
    const lines: number[] = []
    fleet.start()
    fleet.watch({ id: 's1', onDetail: () => {}, onLine: (l) => lines.push(l.seq) })
    FakeES.open[0].emit('line', { seq: 41 })
    FakeES.open[0].emit('line', { seq: 42 })
    doc.set('hidden')
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS + 1)
    doc.set('visible')
    expect(FakeES.open).toHaveLength(1)
    expect(FakeES.open[0].url).toBe('/api/events?server=s1&since=42')
    expect(lines).toEqual([41, 42])
    fleet.stop()
  })

  it('opens nothing for a server picked while hidden until the page is shown', () => {
    const fleet = useFleet()
    fleet.start()
    doc.set('hidden')
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS + 1)
    fleet.watch({ id: 's2', onDetail: () => {}, onLine: () => {} })
    expect(FakeES.open).toHaveLength(0)
    doc.set('visible')
    expect(FakeES.open.map((e) => e.url)).toEqual(['/api/events?server=s2'])
    fleet.stop()
  })

  it('a tab opened in the background does not keep its connection', () => {
    doc.visibilityState = 'hidden'
    const fleet = useFleet()
    fleet.start()
    vi.advanceTimersByTime(HIDDEN_CLOSE_MS + 1)
    expect(FakeES.open).toHaveLength(0)
    doc.set('visible')
    expect(FakeES.open).toHaveLength(1)
    fleet.stop()
    expect(FakeES.open).toHaveLength(0)
    expect(doc.listeners()).toBe(0)
  })
})
