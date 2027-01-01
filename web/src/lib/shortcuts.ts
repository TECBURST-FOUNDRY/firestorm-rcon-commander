// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Keyboard shortcuts and the commands of the palette: one list, so that the palette shows every shortcut by itself. A
// page adds its own while it is shown (`useCommands`). What a key press means is decided by `pick`, which is pure.
import { computed, onScopeDispose, ref, shallowReactive, watch, type Component } from 'vue'
import { searchText } from '../i18n/bidi'
import { topDialog } from './openDialogs'

export type Group = 'nav' | 'server' | 'actions' | 'table'
export interface Command {
  id: string
  group: Group
  label: string
  icon?: Component
  /** "mod+k", "alt+p", "/", "shift+F10"; mod is Ctrl, on a Mac Cmd */
  keys?: string
  /** none: only listed (the keys of a table work where the table has the focus) */
  run?: () => void
  /** works while typing and with a dialog open too. Only for a combination that types nothing. */
  always?: boolean
  /** works in a search field too: a search is how one looks for something, and the palette is the wider one */
  inSearch?: boolean
}

export interface Press {
  key: string
  code?: string
  ctrlKey?: boolean
  metaKey?: boolean
  altKey?: boolean
  shiftKey?: boolean
  repeat?: boolean
  isComposing?: boolean
}
/** `search`: the field that takes the text is a search field. */
export interface Where {
  typing: boolean
  search?: boolean
  dialog: boolean
  letters: boolean
  mac: boolean
}

const parts = (keys: string) => {
  const p = keys.split('+')
  const key = p.pop() || '+'
  return { key, mods: new Set(p) }
}
/** Without Ctrl, Cmd or Alt: a single key, which speech input or a stray hand can press; it can be switched off. */
export const isLetter = (keys: string) => {
  const { key, mods } = parts(keys)
  return key.length === 1 && !mods.has('mod') && !mods.has('alt')
}

export function matches(keys: string, e: Press, mac: boolean): boolean {
  const { key, mods } = parts(keys)
  const mod = mac ? !!e.metaKey : !!e.ctrlKey
  const other = mac ? !!e.ctrlKey : !!e.metaKey
  if (mod !== mods.has('mod') || other || !!e.altKey !== mods.has('alt')) return false
  // Alt+P types "π" on a Mac: go by the key's place
  const hit =
    mods.has('alt') && /^[a-z]$/.test(key)
      ? e.code === `Key${key.toUpperCase()}`
      : e.key.toLowerCase() === key.toLowerCase()
  // "?" needs Shift on some keyboards and not on others: for a sign the sign itself decides
  const sign = key.length === 1 && !/[a-z]/i.test(key) && !mods.size
  return hit && (sign || !!e.shiftKey === mods.has('shift'))
}

/** The command a key press means, if any. */
export function pick<C extends Pick<Command, 'keys' | 'run' | 'always' | 'inSearch'>>(
  list: readonly C[],
  e: Press,
  w: Where,
): C | undefined {
  if (e.isComposing || e.repeat) return undefined
  return list.find(
    (c) =>
      c.keys &&
      c.run &&
      (c.always || ((!w.typing || (w.search && c.inSearch)) && !w.dialog && (w.letters || !isLetter(c.keys)))) &&
      matches(c.keys, e, w.mac),
  )
}

/** Does the element take text (or keys of its own)? */
export function takesText(
  el: { tagName?: string; type?: string; isContentEditable?: boolean } | null | undefined,
): boolean {
  if (!el?.tagName) return false
  if (el.isContentEditable) return true
  const tag = el.tagName.toLowerCase()
  if (tag === 'textarea' || tag === 'select') return true
  return (
    tag === 'input' &&
    !['checkbox', 'radio', 'button', 'submit', 'reset', 'range', 'color', 'file'].includes(el.type ?? 'text')
  )
}

/** Commands whose name holds every word typed; a name that starts with the text first. */
export function findCommands<C extends { label: string }>(list: readonly C[], q: string): C[] {
  const text = searchText(q.trim())
  if (!text) return [...list]
  const words = text.split(/\s+/)
  const name = (c: C) => searchText(c.label) // in Arabic a name in the label stands between isolating characters
  const hits = list.filter((c) => words.every((w) => name(c).includes(w)))
  const first = (c: C) => (name(c).startsWith(text) ? 0 : 1)
  return hits
    .map((c, i) => ({ c, i }))
    .sort((a, b) => first(a.c) - first(b.c) || a.i - b.i)
    .map((x) => x.c)
}

/** The caps to draw for a combination: ['Ctrl', 'K']. `name` gives the localized words. */
export function caps(keys: string, mac: boolean, name: (k: 'ctrl' | 'shift' | 'space' | 'enter') => string): string[] {
  const { key, mods } = parts(keys)
  const words: Record<string, string> = {
    ' ': name('space'),
    Enter: name('enter'),
    Escape: 'Esc',
    ArrowUp: '↑',
    ArrowDown: '↓',
  }
  return [
    ...(mods.has('mod') ? [mac ? '⌘' : name('ctrl')] : []),
    ...(mods.has('alt') ? [mac ? '⌥' : 'Alt'] : []),
    ...(mods.has('shift') ? [name('shift')] : []),
    words[key] ?? (key.length === 1 ? key.toUpperCase() : key),
  ]
}

/* ---- The living list ---- */

export const isMac = typeof navigator !== 'undefined' && /mac|iphone|ipad/i.test(navigator.platform)
const sources = shallowReactive(new Set<() => Command[]>())
export const commands = computed(() => [...sources].flatMap((f) => f()))

const LETTERS_KEY = 'panel.letterKeys'
export const letterKeys = ref(
  (() => {
    try {
      return localStorage.getItem(LETTERS_KEY) !== '0'
    } catch {
      return true
    }
  })(),
)
watch(letterKeys, (v) => {
  try {
    localStorage.setItem(LETTERS_KEY, v ? '1' : '0')
  } catch {
    /* private mode */
  }
})

/** The commands of this component, for as long as it lives. */
export function useCommands(get: () => Command[]) {
  sources.add(get)
  onScopeDispose(() => {
    sources.delete(get)
  })
}

/** Called once, by the shell. */
export function useShortcutKeys() {
  const onKey = (e: KeyboardEvent) => {
    if (e.defaultPrevented) return
    const at = document.activeElement as HTMLElement | null
    const c = pick(commands.value, e, {
      typing: takesText(at),
      search: at instanceof HTMLInputElement && at.type === 'search',
      dialog: !!topDialog(),
      letters: letterKeys.value,
      mac: isMac,
    })
    if (c) {
      e.preventDefault()
      c.run!()
    }
  }
  window.addEventListener('keydown', onKey)
  onScopeDispose(() => window.removeEventListener('keydown', onKey))
}
