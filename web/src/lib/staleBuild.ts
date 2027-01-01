// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { useToasts } from '../stores/toast'
import { i18n } from '../i18n'

// A tab that stays open across an update asks for files of the old build (their names carry a hash), and the server
// answers 404: a page not loaded yet does nothing when clicked. The fix is to load the new index.html, once, onto the
// page the person asked for. A form that is open must never be thrown away by a reload nobody asked for, so only two
// things do it: a click that navigates, and a page that notices the update itself while there is nothing on it to lose
// (stores/build.ts); otherwise that page says so and offers a button.

const CHUNK_ERROR =
  /Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed|Unable to preload CSS|Loading chunk .* failed|ChunkLoadError/i

/** Is this the failure of loading a file of the build (rather than an error in the page's own code)? */
export function isChunkError(e: unknown): boolean {
  const msg = e instanceof Error ? `${e.name}: ${e.message}` : String(e)
  return CHUNK_ERROR.test(msg)
}

/** The entry script of an index.html: its name changes with every build. */
export function entryOf(html: string): string | null {
  for (const m of html.matchAll(/<script\b[^>]*>/gi)) {
    const tag = m[0]
    if (!/\btype\s*=\s*["']?module/i.test(tag)) continue
    const src = /\bsrc\s*=\s*["']([^"']+)["']/i.exec(tag)
    if (src) return src[1]!
  }
  return null
}

export type Outcome = 'reloaded' | 'connection' | 'failed' | 'loop'

export interface RecoverDeps {
  /** the index.html as the server has it now; rejects when the server cannot be reached */
  fetchIndex: () => Promise<{ status: number; text: string }>
  /** the entry script of the page that runs now */
  currentEntry: () => string | null
  storage: Pick<Storage, 'getItem' | 'setItem'>
  now: () => number
  reload: (target: string) => void
  /** what to tell the person: the server cannot be reached, or the page cannot be loaded */
  say: (kind: 'connectionLost' | 'loadFailed') => void
}

export const RELOAD_KEY = 'rcon.staleReloadAt'
/** a second reload within this time is not made: whatever is wrong, another one does not fix it */
export const RELOAD_GAP_MS = 60_000

/**
 * A file of the build did not load. When the server has a different index.html now, load it onto `target` (once);
 * when it cannot be reached say so; otherwise say that the page could not be loaded. Never loops.
 */
export async function recoverFromStaleBuild(target: string, d: RecoverDeps): Promise<Outcome> {
  let res: { status: number; text: string }
  try {
    res = await d.fetchIndex()
  } catch {
    d.say('connectionLost')
    return 'connection'
  }
  if (res.status === 0 || res.status === 502 || res.status === 503 || res.status === 504) {
    d.say('connectionLost')
    return 'connection'
  }
  const fresh = res.status === 200 ? entryOf(res.text) : null
  const mine = d.currentEntry()
  if (fresh && mine && fresh !== mine) {
    const last = Number(d.storage.getItem(RELOAD_KEY) ?? 0)
    if (last && d.now() - last < RELOAD_GAP_MS) {
      d.say('loadFailed')
      return 'loop'
    }
    d.storage.setItem(RELOAD_KEY, String(d.now()))
    d.reload(target)
    return 'reloaded'
  }
  d.say('loadFailed')
  return 'failed'
}

/** Does the server have another build than the page that runs? An update restarts the server, so a stream that opens again is the moment to ask. */
export async function isNewerBuild(d: Pick<RecoverDeps, 'fetchIndex' | 'currentEntry'>): Promise<boolean> {
  try {
    const res = await d.fetchIndex()
    const fresh = res.status === 200 ? entryOf(res.text) : null
    const mine = d.currentEntry()
    return !!fresh && !!mine && fresh !== mine
  } catch {
    return false
  }
}

/** May a page be loaded anew without asking? Not when it is busy (an open dialog, a change on its way), with typed text or something marked data-keep (output that is only on this page). */
export function nothingToLose(root: ParentNode, busy: boolean): boolean {
  if (busy || root.querySelector('[data-keep]')) return false
  return ![
    ...root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>(
      'input:not([type=search]):not([type=checkbox]):not([type=radio]), textarea',
    ),
  ].some((x) => x.value !== '')
}

/** The browser's way: used by the router, the lazy views and the check for a new build. */
export function browserDeps(): RecoverDeps {
  let storage: Pick<Storage, 'getItem' | 'setItem'>
  try {
    storage = sessionStorage
  } catch {
    const m = new Map<string, string>()
    storage = { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => void m.set(k, v) }
  }
  return {
    fetchIndex: async () => {
      const r = await fetch('/', { cache: 'no-store', credentials: 'same-origin', headers: { Accept: 'text/html' } })
      return { status: r.status, text: r.status === 200 ? await r.text() : '' }
    },
    currentEntry: () =>
      document.querySelector<HTMLScriptElement>('script[type="module"][src]')?.getAttribute('src') ?? null,
    storage,
    now: () => Date.now(),
    reload: (t) => location.assign(t),
    say: (kind) =>
      useToasts().error(
        kind === 'connectionLost' ? i18n.global.t('boot.connectionLost') : i18n.global.t('boot.loadFailed'),
      ),
  }
}
export const recoverInBrowser = (target: string): Promise<Outcome> => recoverFromStaleBuild(target, browserDeps())
