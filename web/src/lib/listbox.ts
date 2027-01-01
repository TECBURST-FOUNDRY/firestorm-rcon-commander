// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Keyboard behaviour of a collapsible listbox (WAI-ARIA APG "listbox" with a menu button), as pure
// functions so it can be tested without a DOM. The component only applies the result.

export interface ListboxKeyState {
  /** Index of the highlighted option. */
  active: number
  /** Number of options. */
  count: number
  /** Whether the popup is open. */
  open: boolean
}
export type ListboxAction =
  | { type: 'open'; active?: number }
  | { type: 'close' }
  | { type: 'move'; active: number }
  | { type: 'select'; active: number }
  | { type: 'typeahead'; char: string }
  | { type: 'none' }

const clamp = (i: number, count: number) => Math.max(0, Math.min(count - 1, i))

/** Map a keydown to an action. `key` is KeyboardEvent.key. Modified keys (Ctrl, Alt, Meta) are left alone. */
export function listboxKey(key: string, s: ListboxKeyState, mod = false): ListboxAction {
  if (mod) return { type: 'none' }
  if (!s.open) {
    if (key === 'ArrowDown' || key === 'ArrowUp' || key === 'Enter' || key === ' ') return { type: 'open' }
    if (key === 'Home') return { type: 'open', active: 0 }
    if (key === 'End') return { type: 'open', active: s.count - 1 }
    if (key.length === 1) return { type: 'typeahead', char: key }
    return { type: 'none' }
  }
  switch (key) {
    case 'ArrowDown':
      return { type: 'move', active: clamp(s.active + 1, s.count) }
    case 'ArrowUp':
      return { type: 'move', active: clamp(s.active - 1, s.count) }
    case 'Home':
      return { type: 'move', active: 0 }
    case 'End':
      return { type: 'move', active: s.count - 1 }
    case 'Enter':
    case ' ':
      return { type: 'select', active: s.active }
    case 'Escape':
    case 'Tab':
      return { type: 'close' }
    default:
      return key.length === 1 ? { type: 'typeahead', char: key } : { type: 'none' }
  }
}

export const TYPEAHEAD_MS = 700

/** Type-ahead buffer: characters typed within TYPEAHEAD_MS of each other form one prefix. */
export function typeahead(buffer: string, last: number, char: string, now: number): string {
  return (now - last > TYPEAHEAD_MS ? '' : buffer) + char.toLowerCase()
}

/**
 * The option a type-ahead prefix selects. A single repeated letter cycles through the options that
 * start with it. `labels[i]` lists every string an option answers to (its native name and its code),
 * so typing "ru" or "de" reaches Русский or Deutsch with a Latin keyboard.
 */
export function typeaheadMatch(labels: string[][], active: number, prefix: string): number {
  if (!prefix) return -1
  const n = labels.length
  const repeated = prefix.length > 1 && [...prefix].every((c) => c === prefix[0])
  const p = repeated ? prefix[0]! : prefix
  const start = repeated || p.length === 1 ? active + 1 : active
  for (let k = 0; k < n; k++) {
    const i = (start + k) % n
    if (labels[i]!.some((l) => l.toLowerCase().startsWith(p))) return i
  }
  return -1
}
