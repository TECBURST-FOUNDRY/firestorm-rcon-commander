// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { effectScope } from 'vue'
import { useBulkRun } from './bulkRun'

function run(send: (x: string, stopped: () => boolean) => Promise<unknown>, more: { single?: boolean } = {}) {
  const scope = effectScope()
  const f = { after: vi.fn(), settled: vi.fn(), closed: vi.fn(), tell: vi.fn(), sender: vi.fn(() => send) }
  const r = scope.run(() =>
    useBulkRun<string>({
      action: () => ({
        title: 'Stop (3)',
        targets: ['a', 'b', 'c'],
        ready: true,
        nameOf: (x) => x.toUpperCase(),
        sender: f.sender,
        after: f.after,
        ...more,
      }),
      words: {
        done: (n, all) => `${n}/${all}`,
        failed: (n) => `failed ${n}:`,
        unsent: (n) => `unsent ${n}`,
        why: (e) => (e as Error).message,
      },
      tell: f.tell,
      settled: f.settled,
      closed: f.closed,
    }),
  )!
  return { ...f, ...r, scope }
}
describe('a bulk run', () => {
  it('reads the list again at the end, also when the page was left or got its other layout meanwhile', async () => {
    let answer = () => {}
    const r = run((x) =>
      x === 'a'
        ? new Promise<void>((ok) => {
            answer = ok
          })
        : Promise.resolve(),
    )
    r.ask()
    const end = r.go()
    r.scope.stop() // the component is gone
    expect(r.after).not.toHaveBeenCalled()
    answer()
    await end
    expect(r.after).toHaveBeenCalledTimes(1)
    expect(r.tell).toHaveBeenCalledWith('info', 'Stop (3). 1/3 unsent 2', undefined)
  })
  it('shows who it failed for, and reads the list again then too', async () => {
    const r = run((x) => (x === 'b' ? Promise.reject(new Error('no')) : Promise.resolve()))
    r.ask()
    await r.go()
    expect(r.phase.value).toBe('end')
    expect(r.result.value.failed.map((f) => f.target)).toEqual(['b'])
    expect(r.settled).toHaveBeenCalledWith(['a', 'c'])
    expect(r.after).toHaveBeenCalledTimes(1)
  })
  it('says why the only one failed when its dialog is gone', async () => {
    const some = async (bad: string[]) => {
      const r = run((x) => (bad.includes(x) ? Promise.reject(new Error('no reach')) : Promise.resolve()))
      r.ask()
      const end = r.go()
      r.open.value = false
      r.open.value = false // the second close leaves it
      await end
      return r.tell.mock.calls[0]
    }
    expect(await some(['a'])).toEqual(['info', 'Stop (3). 0/3 unsent 2', 'failed 1: A: no reach'])
  })
  it('leaves the selection alone when it was asked for one row, whatever is asked next', async () => {
    const r = run(() => Promise.resolve(), { single: true })
    r.ask()
    await r.go()
    expect(r.settled).not.toHaveBeenCalled()
    expect(r.after).toHaveBeenCalledTimes(1)
  })
  it('starts once, however often it is confirmed', async () => {
    const r = run(() => Promise.resolve())
    r.ask()
    await Promise.all([r.go(), r.go()])
    expect(r.sender).toHaveBeenCalledTimes(1)
    expect(r.tell).toHaveBeenCalledWith('ok', 'Stop (3). 3/3')
  })
})
