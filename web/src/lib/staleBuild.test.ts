// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import {
  entryOf,
  isChunkError,
  isNewerBuild,
  nothingToLose,
  recoverFromStaleBuild,
  RELOAD_GAP_MS,
  type RecoverDeps,
} from './staleBuild'

const page = (entry: string) =>
  `<!doctype html><html><head><script type="module" crossorigin src="${entry}"></script><link rel="stylesheet" href="/assets/index-x.css"></head><body></body></html>`

function deps(over: Partial<RecoverDeps> & { html?: string; entry?: string | null } = {}) {
  const store = new Map<string, string>()
  const d = {
    fetchIndex: vi.fn(async () => ({ status: 200, text: over.html ?? page('/assets/index-NEW.js') })),
    currentEntry: () => (over.entry === undefined ? '/assets/index-OLD.js' : over.entry),
    storage: { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) },
    now: () => 1_000_000,
    reload: vi.fn(),
    say: vi.fn(),
    ...over,
  } as RecoverDeps & { reload: ReturnType<typeof vi.fn>; say: ReturnType<typeof vi.fn> }
  return { d, store }
}

describe('isChunkError / entryOf', () => {
  it('knows the failure of loading a file of the build in each browser', () => {
    for (const m of [
      'Failed to fetch dynamically imported module: https://x/assets/Foo-1.js',
      'error loading dynamically imported module',
      'Importing a module script failed.',
      'Unable to preload CSS for /assets/a.css',
    ])
      expect(isChunkError(new TypeError(m))).toBe(true)
    expect(isChunkError(new Error('x is undefined'))).toBe(false)
    expect(isChunkError(undefined)).toBe(false)
  })
  it('reads the module entry out of index.html', () => {
    expect(entryOf(page('/assets/index-abc.js'))).toBe('/assets/index-abc.js')
    expect(entryOf('<script src="/theme.js"></script><script type="module" src="/a.js"></script>')).toBe('/a.js')
    expect(entryOf('<html></html>')).toBeNull()
  })
})

describe('recoverFromStaleBuild', () => {
  it('loads the new index onto the page that was asked for when the build changed', async () => {
    const { d } = deps()
    expect(await recoverFromStaleBuild('/servers/a/log', d)).toBe('reloaded')
    expect(d.reload).toHaveBeenCalledWith('/servers/a/log')
    expect(d.say).not.toHaveBeenCalled()
  })
  it('never reloads twice in a row: a second failure right after says so instead of looping', async () => {
    const { d } = deps()
    expect(await recoverFromStaleBuild('/a', d)).toBe('reloaded')
    expect(await recoverFromStaleBuild('/a', d)).toBe('loop')
    expect(d.reload).toHaveBeenCalledTimes(1)
    expect(d.say).toHaveBeenCalledWith('loadFailed')
    const later = deps({ now: () => 1_000_000 + RELOAD_GAP_MS + 1 })
    later.store.set('rcon.staleReloadAt', '1000000')
    expect(await recoverFromStaleBuild('/a', later.d)).toBe('reloaded')
  })
  it('does not reload when the index is the same one (the file is missing for another reason)', async () => {
    const { d } = deps({ html: page('/assets/index-OLD.js') })
    expect(await recoverFromStaleBuild('/a', d)).toBe('failed')
    expect(d.reload).not.toHaveBeenCalled()
    expect(d.say).toHaveBeenCalledWith('loadFailed')
  })
  it('says "connection lost" when the server cannot be reached, and does not reload', async () => {
    for (const fetchIndex of [
      async () => {
        throw new TypeError('Failed to fetch')
      },
      async () => ({ status: 503, text: '' }),
      async () => ({ status: 502, text: '' }),
    ]) {
      const { d } = deps({ fetchIndex })
      expect(await recoverFromStaleBuild('/a', d)).toBe('connection')
      expect(d.say).toHaveBeenCalledWith('connectionLost')
      expect(d.reload).not.toHaveBeenCalled()
    }
  })
})

describe('a page that notices an update itself', () => {
  it('compares its own entry with the one the server has', async () => {
    expect(await isNewerBuild(deps().d)).toBe(true)
    expect(await isNewerBuild(deps({ html: page('/assets/index-OLD.js') }).d)).toBe(false)
  })
  it('takes nothing but a clear answer for an update', async () => {
    expect(
      await isNewerBuild(
        deps({
          fetchIndex: async () => {
            throw new Error('down')
          },
        }).d,
      ),
    ).toBe(false)
    expect(
      await isNewerBuild(deps({ fetchIndex: async () => ({ status: 502, text: page('/assets/index-NEW.js') }) }).d),
    ).toBe(false)
    expect(await isNewerBuild(deps({ html: '<html>login of a proxy</html>' }).d)).toBe(false)
    expect(await isNewerBuild(deps({ entry: null }).d)).toBe(false)
  })
  it('loads anew by itself only when nothing is lost', () => {
    const root = (o: { values?: string[]; keep?: boolean }) =>
      ({
        querySelector: (s: string) => (s === '[data-keep]' && o.keep ? {} : null),
        querySelectorAll: () => (o.values ?? []).map((value) => ({ value })),
      }) as unknown as ParentNode
    expect(nothingToLose(root({ values: ['', ''] }), false)).toBe(true)
    expect(nothingToLose(root({}), true)).toBe(false)
    expect(nothingToLose(root({ values: ['', 'half a sentence'] }), false)).toBe(false)
    expect(nothingToLose(root({ keep: true }), false)).toBe(false)
  })
})
