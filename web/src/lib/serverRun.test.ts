// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { ServerSummary, streamEvents } from '../api'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { useBulkRun } from './bulkRun'
import { Refused } from './playerActions'
import { runServer } from './serverRun'

const { servers, server, runtime, stream } = vi.hoisted(() => ({
  servers: vi.fn(),
  server: vi.fn(),
  runtime: vi.fn(),
  stream: vi.fn(),
}))
vi.mock('../api', async (load) => ({
  ...(await load<object>()),
  api: { servers, server, runtime },
  streamEvents: stream,
}))

const row = (id: string, o: Partial<ServerSummary> = {}) =>
  ({
    id,
    name: id,
    runtime: 'systemd',
    service: 'active',
    pending: null,
    state: 'online',
    players: 5,
    playersKnown: true,
    updateCommandSet: true,
    tags: [],
    ...o,
  }) as unknown as ServerSummary
beforeEach(() => {
  setActivePinia(createPinia())
  for (const f of [servers, server, runtime]) f.mockReset()
  runtime.mockImplementation((id: string) => Promise.resolve(row(id, { service: 'inactive' })))
  vi.spyOn(useAuth(), 'can').mockReturnValue(true)
})

describe('an action for a server', () => {
  it('looks at the list first, not at the detail with its players, and keeps what it saw', async () => {
    servers.mockResolvedValue([row('a', { players: 7 }), row('b')])
    await expect(runServer('stop', 'a', { bulk: false, seen: 0 })).rejects.toBeInstanceOf(Refused)
    expect(useFleet().byId('a')?.players).toBe(7)
    expect([server.mock.calls.length, runtime.mock.calls.length]).toEqual([0, 0])
    await runServer('stop', 'a', { bulk: false, seen: 7 })
    expect(runtime).toHaveBeenCalledExactlyOnceWith('a', 'stop')
    expect(useFleet().byId('a')?.service).toBe('inactive')
  })
  it('believes the stream when it told something newer than the answer', async () => {
    let on: Parameters<typeof streamEvents>[0] | undefined
    stream.mockImplementation((h: typeof on) => {
      on = h
      return { stop() {}, suspend() {}, resume() {} }
    })
    useFleet().start()
    servers.mockImplementation(() => {
      on?.onServer(row('a', { players: 1 }))
      return Promise.resolve([row('a', { players: 0 })])
    })
    await expect(runServer('stop', 'a', { bulk: false, seen: 0 })).rejects.toBeInstanceOf(Refused)
    expect(runtime).not.toHaveBeenCalled()
  })
  it('says so when the server is gone', async () => {
    servers.mockResolvedValue([row('b')])
    await expect(runServer('stop', 'a', { bulk: false })).rejects.toMatchObject({ status: 404 })
  })
  it('names the number that was unknown at the question', async () => {
    servers.mockResolvedValue([row('a')])
    await expect(runServer('stop', 'a', { bulk: false, seen: null })).rejects.toThrow(/5/)
  })
})

describe('a run that is stopped while it looks', () => {
  function start() {
    let answer = (_?: unknown) => {},
      fail = (_?: unknown) => {}
    servers.mockImplementation(
      () =>
        new Promise((ok, no) => {
          answer = () => ok([row('a'), row('b')])
          fail = no
        }),
    )
    const tell = vi.fn(),
      scope = effectScope()
    const r = scope.run(() =>
      useBulkRun<string>({
        action: () => ({
          title: 'Stop',
          targets: ['a', 'b'],
          ready: true,
          nameOf: (x) => x,
          sender: () => (x, stopped) => runServer('stop', x, { bulk: true, seen: 5, stopped }),
        }),
        words: {
          done: (n, all) => `${n}/${all}`,
          failed: (n) => `failed ${n}`,
          unsent: (n) => `unsent ${n}`,
          why: String,
        },
        tell,
        settled: () => {},
        closed: () => {},
      }),
    )!
    r.ask()
    return { ...r, scope, tell, end: r.go(), answer: () => answer(), fail: () => fail(new Error('network')) }
  }
  it('sends nothing after Stop, or after Escape', async () => {
    for (const how of ['stop', 'close'] as const) {
      const r = start()
      if (how === 'stop') r.stop()
      else r.open.value = false
      r.answer()
      await r.end
      expect(r.phase.value).toBe('end')
      expect(r.result.value).toMatchObject({ ok: [], failed: [], unsent: ['a', 'b'] })
    }
    expect(runtime).not.toHaveBeenCalled()
  })
  it('sends nothing after the second close, nor when the page is left', async () => {
    for (const how of ['close', 'leave'] as const) {
      const r = start()
      if (how === 'leave') r.scope.stop()
      else {
        r.open.value = false
        r.open.value = false
      }
      r.answer()
      await r.end
      expect(r.tell).toHaveBeenCalledWith('info', 'Stop. 0/2 unsent 2', undefined)
    }
    expect(runtime).not.toHaveBeenCalled()
  })
  it('counts it as not sent, not as failed, when the look itself fails', async () => {
    const r = start()
    r.stop()
    r.fail()
    await r.end
    expect(r.result.value).toMatchObject({ failed: [], unsent: ['a', 'b'] })
  })
  it('sends to all when nobody stops it', async () => {
    const r = start()
    r.answer()
    await vi.waitFor(() => expect(servers).toHaveBeenCalledTimes(2))
    r.answer()
    await r.end
    expect(runtime.mock.calls).toEqual([
      ['a', 'stop'],
      ['b', 'stop'],
    ])
  })
})
