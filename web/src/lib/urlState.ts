// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The state of a list in the address (?team=GDI&sort=score.desc&sel=101,104), so that back, reload and links work.
// An address ends up in the browser's history, in logs and in chats: no IP, HWID, UUID or SteamID may get into it. Rows are
// named by the key the API gives them, and a search text that looks like an identifier stays out (`shareable`).
import { onScopeDispose } from 'vue'
import { useRoute, useRouter, type LocationQuery, type LocationQueryRaw } from 'vue-router'
import { containsSensitive } from './masker'
import type { Sort } from './dataTable'

export type Patch = Record<string, string | undefined>

/** The query with the changes; an empty value takes the key out. */
export function patched(query: LocationQuery, patch: Patch): LocationQueryRaw {
  const out: LocationQueryRaw = { ...query }
  for (const [k, v] of Object.entries(patch)) { if (v) out[k] = v; else delete out[k] }
  return out
}

/** Only the query changed (a filter, an open row), not the page. The very first navigation comes from nowhere (nothing matched). */
export const samePage = (to: { path: string }, from: { path: string; matched: readonly unknown[] }) => from.matched.length > 0 && to.path === from.path

export const one = (v: unknown): string => { const x = Array.isArray(v) ? v[0] : v; return typeof x === 'string' ? x : '' }

export function parseSort<K extends string>(v: unknown, keys: readonly K[]): Sort<K> | null {
  const [key, dir, rest] = one(v).split('.')
  return rest === undefined && keys.includes(key as K) && (dir === 'asc' || dir === 'desc') ? { key: key as K, dir } : null
}
export const fmtSort = (s: Sort) => `${s.key}.${s.dir}`

/** Row keys: short numbers, as the API gives them; anything else is not taken from an address nor put into one. */
const KEY = /^\d{1,9}$/
const MAX_KEYS = 200
export const parseKeys = (v: unknown): string[] => [...new Set(one(v).split(',').filter((x) => KEY.test(x)))].slice(0, MAX_KEYS)
export const fmtKeys = (ids: Iterable<string>) => [...ids].filter((x) => KEY.test(x)).slice(0, MAX_KEYS).join(',')
export const parseKey = (v: unknown) => (KEY.test(one(v)) ? one(v) : '')

// The beginning of an identifier, while it is typed or pasted in part. Rather one search too many that a reload forgets
// than an address with a piece of somebody's IP in it.
const PART = [
  /\d{1,3}\.\d{0,3}/, // 192.168
  /[0-9a-f]*:[0-9a-f]*:/i, // 2001:db8:
  /[0-9a-f]{3,}-[0-9a-f]{3,}/i, // a076c4156-3071
  /(?=[a-z]*\d)m?[0-9a-f]{6,}/i, // mEFD823, 0x011000
  /0x[0-9a-f]+/i, /\d{6,}/,
]
export const looksPrivate = (text: string) => containsSensitive(text) || PART.some((r) => r.test(text))
/** The search text as it may stand in the address: '' when it could be an identifier. */
export const shareable = (text: string) => (looksPrivate(text) ? '' : text.trim().slice(0, 80))

/**
 * Writes to the address. Changes made in the same moment become one step (two writes in a row would undo each other,
 * because both start from the address before them). `push`: "back" returns to the state before; else the entry is replaced.
 */
export function useQueryWriter() {
  const route = useRoute()
  const router = useRouter()
  let waiting: Patch | null = null
  let push = false
  let path = ''
  // where the user is going right now: the route stays the old one while the next page loads, and a write would cancel the way there
  let going: string | null = null
  const off = [router.beforeEach((to) => { going = to.path }), router.afterEach(() => { going = null }), router.onError(() => { going = null })]
  onScopeDispose(() => off.forEach((f) => f()))
  function flush() {
    const patch = waiting
    const step = push
    waiting = null; push = false
    if (!patch || route.path !== path || (going !== null && going !== path)) return // the page was left meanwhile, or is being left
    const query = patched(route.query, patch)
    if (router.resolve({ query }).fullPath === route.fullPath) return
    void (step ? router.push : router.replace)({ query })
  }
  return (patch: Patch, opts: { push?: boolean } = {}) => {
    if (!waiting) { waiting = {}; path = route.path; setTimeout(flush) }
    Object.assign(waiting, patch)
    push ||= !!opts.push
  }
}
