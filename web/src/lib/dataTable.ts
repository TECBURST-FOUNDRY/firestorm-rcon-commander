// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The rules of the desktop table (components/DataTable.vue): sorting, selection, keyboard, columns. Pure, so they are
// unit tested. Rows are known by their key, never by their place: a live list sorts itself anew under the user.
import type { Component } from 'vue'

export type SortDir = 'asc' | 'desc'
export interface Sort<K extends string = string> {
  key: K
  dir: SortDir
}

export interface Column<K extends string = string> {
  key: K
  label: string
  /** the header sorts by this column */
  sortable?: boolean
  /** numbers stand at the end, in tabular figures */
  end?: boolean
  /** shown only when the table is at least this many pixels wide; without it always */
  from?: number
  /** names the row: its cells are row headers */
  head?: boolean
  /** classes of every cell of the column (a width, for example) */
  cls?: string
}

/** One entry of a row's menu; the same list serves the "..." button and the context menu. */
export interface MenuItem {
  key: string
  label: string
  icon?: Component
  danger?: boolean
  disabled?: boolean
  /** a line above it */
  apart?: boolean
  run: () => void
}

export const visibleColumns = <K extends string>(cols: readonly Column<K>[], width: number) =>
  cols.filter((c) => !c.from || width >= c.from)

export const flip = (d: SortDir): SortDir => (d === 'asc' ? 'desc' : 'asc')
/** A click on a header: the same column flips the direction, another one starts at its natural direction. */
export const sortAfterClick = <K extends string>(cur: Sort<K>, key: K, natural: (k: K) => SortDir): Sort<K> =>
  cur.key === key ? { key, dir: flip(cur.dir) } : { key, dir: natural(key) }
export const ariaSort = (cur: Sort | undefined, key: string) =>
  cur?.key !== key ? 'none' : cur.dir === 'asc' ? 'ascending' : 'descending'

/** A new array in the order of `value`; ties keep the order of their keys, so that a live list does not jump. */
export function sortRows<T>(
  list: readonly T[],
  value: (x: T) => string | number,
  dir: SortDir,
  key: (x: T) => string,
): T[] {
  const sign = dir === 'asc' ? 1 : -1
  const compare = (a: string | number, b: string | number) =>
    typeof a === 'string' || typeof b === 'string'
      ? String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' })
      : a === b
        ? 0
        : a < b
          ? -1
          : 1
  return list
    .map((x) => ({ x, v: value(x) }))
    .sort((a, b) => sign * compare(a.v, b.v) || compare(key(a.x), key(b.x)))
    .map((r) => r.x)
}

/* ---- Selection ---- */

/** `anchor`: where a range starts, the row picked last without Shift. `base`: what was selected before the range. */
export interface Selection {
  ids: ReadonlySet<string>
  anchor: string | null
  base: ReadonlySet<string>
}
export const selectionOf = (ids: Iterable<string>, anchor: string | null = null): Selection => {
  const s = new Set(ids)
  return { ids: s, anchor, base: s }
}
export const NOTHING: Selection = selectionOf([])

export function toggleRow(s: Selection, id: string): Selection {
  const ids = new Set(s.ids)
  if (!ids.delete(id)) ids.add(id)
  return selectionOf(ids, id)
}

/**
 * Select from the anchor to `to`, in the order shown now; a range that gets shorter lets the rows go again. An anchor
 * that is gone (or none) makes it a single row, or a range from `from` (the row the keyboard was on).
 */
export function rangeTo(s: Selection, order: readonly string[], to: string, from: string = to): Selection {
  const b = order.indexOf(to)
  if (b < 0) return s
  let { anchor, base } = s
  if (anchor === null || !order.includes(anchor)) {
    anchor = order.includes(from) ? from : to
    base = s.ids
  }
  const a = order.indexOf(anchor)
  return { ids: new Set([...base, ...order.slice(Math.min(a, b), Math.max(a, b) + 1)]), anchor, base }
}

export function allState(s: Selection, order: readonly string[]): 'none' | 'some' | 'all' {
  const n = order.filter((id) => s.ids.has(id)).length
  return n === 0 ? 'none' : n === order.length ? 'all' : 'some'
}

/** The checkbox in the header: selects the rows shown, or takes them out when all of them are in. */
export function toggleAll(s: Selection, order: readonly string[]): Selection {
  const ids = new Set(s.ids)
  const off = allState(s, order) === 'all'
  for (const id of order) {
    if (off) ids.delete(id)
    else ids.add(id)
  }
  return selectionOf(ids)
}

/* ---- Keyboard ---- */

export type TableKey =
  { type: 'none' | 'open' | 'toggle' | 'all' | 'menu' } | { type: 'move'; to: number; extend: boolean }

export interface KeyLike {
  key: string
  shiftKey?: boolean
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
}

/** What a key does on the row at `at` of `count` rows. `page`: how many rows Page up and Page down pass. */
export function tableKey(e: KeyLike, at: number, count: number, page = 10): TableKey {
  if (!count) return { type: 'none' }
  const mod = !!e.ctrlKey || !!e.metaKey
  if (e.altKey) return { type: 'none' }
  if (mod) return !e.shiftKey && e.key.toLowerCase() === 'a' ? { type: 'all' } : { type: 'none' }
  const move = (to: number): TableKey => ({
    type: 'move',
    to: Math.min(count - 1, Math.max(0, to)),
    extend: !!e.shiftKey,
  })
  switch (e.key) {
    case 'ArrowDown':
      return move(at + 1)
    case 'ArrowUp':
      return move(at - 1)
    case 'PageDown':
      return move(at + page)
    case 'PageUp':
      return move(at - page)
    case 'Home':
      return move(0)
    case 'End':
      return move(count - 1)
    case 'Enter':
      return { type: 'open' }
    case ' ':
      return { type: 'toggle' }
    case 'ContextMenu':
      return { type: 'menu' }
    case 'F10':
      return e.shiftKey ? { type: 'menu' } : { type: 'none' }
    default:
      return { type: 'none' }
  }
}

/** The row the keyboard is on when the one it was on is gone: the row that took its place, else the last one. */
export function rowAfterChange(
  active: string | null,
  before: readonly string[],
  now: readonly string[],
): string | null {
  if (!now.length) return null
  if (active !== null && now.includes(active)) return active
  const at = active === null ? 0 : before.indexOf(active)
  return now[Math.min(now.length - 1, Math.max(0, at))]!
}

/** The keys an open menu uses itself; every other one goes on to the page (Alt+P hides the identifiers). */
export const menuTakes = (e: KeyLike) =>
  !e.altKey &&
  !e.ctrlKey &&
  !e.metaKey &&
  ['ArrowDown', 'ArrowUp', 'Home', 'End', 'Enter', ' ', 'Escape', 'Tab'].includes(e.key)

/** Arrow keys in a menu go round; entries that are off are passed over. -1: the key is not for the menu. */
export function menuKey(key: string, at: number, items: readonly { disabled?: boolean }[]): number {
  const n = items.length
  if (!items.some((i) => !i.disabled)) return -1
  const from = (start: number, step: number) => {
    let i = (start + n) % n
    while (items[i]!.disabled) i = (i + step + n) % n
    return i
  }
  switch (key) {
    case 'ArrowDown':
      return from(at + 1, 1)
    case 'ArrowUp':
      return from(at < 0 ? n - 1 : at - 1, -1)
    case 'Home':
      return from(0, 1)
    case 'End':
      return from(n - 1, -1)
    default:
      return -1
  }
}
