// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { caps, findCommands, isLetter, matches, pick, takesText, type Where } from './shortcuts'

const run = vi.fn()
const list = [
  { id: 'palette', keys: 'mod+k', run, inSearch: true },
  { id: 'privacy', keys: 'alt+p', run, always: true },
  { id: 'search', keys: '/', run },
  { id: 'help', keys: '?', run },
  { id: 'row', keys: 'ArrowDown' },
]
const at = (w: Partial<Where> = {}): Where => ({ typing: false, dialog: false, letters: true, mac: false, ...w })
const hit = (e: Parameters<typeof pick>[1], w?: Partial<Where>) => pick(list, e, at(w))?.id

describe('shortcuts', () => {
  it('finds the command', () => {
    expect(hit({ key: 'k', ctrlKey: true })).toBe('palette')
    expect(hit({ key: 'K', ctrlKey: true })).toBe('palette') // Caps Lock
    expect(hit({ key: 'k', metaKey: true }, { mac: true })).toBe('palette')
    expect(hit({ key: '/' })).toBe('search')
    expect(hit({ key: '/', shiftKey: true })).toBe('search') // Shift+7 on a German keyboard
    expect(hit({ key: '?', shiftKey: true })).toBe('help')
    expect(hit({ key: 'π', code: 'KeyP', altKey: true }, { mac: true })).toBe('privacy')
  })
  it('does not fire while typing, whatever the combination', () => {
    expect(hit({ key: '/' }, { typing: true })).toBeUndefined()
    expect(hit({ key: '?' }, { typing: true })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true }, { typing: true })).toBeUndefined()
  })
  it('opens the palette from a search field, but nothing else', () => {
    expect(hit({ key: 'k', ctrlKey: true }, { typing: true, search: true })).toBe('palette')
    expect(hit({ key: '/' }, { typing: true, search: true })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true }, { typing: true, search: true, dialog: true })).toBeUndefined()
  })
  it('does not fire behind an open dialog, during text input with an IME or for a held key', () => {
    expect(hit({ key: '/' }, { dialog: true })).toBeUndefined()
    expect(hit({ key: '/', isComposing: true })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true, repeat: true })).toBeUndefined()
  })
  it('hides the identifiers from everywhere: privacy mode is for a running stream', () => {
    expect(hit({ key: 'p', code: 'KeyP', altKey: true }, { typing: true, dialog: true })).toBe('privacy')
  })
  it('single keys can be switched off', () => {
    expect(hit({ key: '/' }, { letters: false })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true }, { letters: false })).toBe('palette')
    expect(isLetter('/')).toBe(true)
    expect(isLetter('mod+k')).toBe(false)
    expect(isLetter('Enter')).toBe(false)
  })
  it('leaves other combinations and listed-only keys alone', () => {
    expect(hit({ key: 'k' })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true, shiftKey: true })).toBeUndefined()
    expect(hit({ key: 'k', ctrlKey: true, altKey: true })).toBeUndefined()
    expect(hit({ key: 'k', metaKey: true })).toBeUndefined()
    expect(hit({ key: 'ArrowDown' })).toBeUndefined()
    expect(matches('shift+F10', { key: 'F10' }, false)).toBe(false)
  })
})

it('knows what takes text', () => {
  expect(takesText({ tagName: 'INPUT', type: 'search' })).toBe(true)
  expect(takesText({ tagName: 'TEXTAREA' })).toBe(true)
  expect(takesText({ tagName: 'DIV', isContentEditable: true })).toBe(true)
  expect(takesText({ tagName: 'INPUT', type: 'checkbox' })).toBe(false)
  expect(takesText({ tagName: 'TR' })).toBe(false)
  expect(takesText(null)).toBe(false)
})

it('finds commands by every word, the ones that start with the text first', () => {
  const l = ['Audit log', 'Log', 'Login providers', 'Servers'].map((label) => ({ label }))
  expect(findCommands(l, 'log').map((c) => c.label)).toEqual(['Log', 'Login providers', 'Audit log'])
  expect(findCommands(l, 'log audit').map((c) => c.label)).toEqual(['Audit log'])
  expect(findCommands(l, ' ')).toHaveLength(4)
  const ar = [{ label: 'فتح \u2068Clan Arena #1\u2069 الآن' }] // a name in an Arabic label is isolated; nobody types that
  expect(findCommands(ar, 'clan arena #1')).toEqual(ar)
  expect(findCommands([{ label: '\u2068Kane\u2069' }, { label: 'a kane' }].reverse(), 'kane')[0]!.label).toContain(
    'Kane',
  )
})

it('draws the keys', () => {
  const name = (k: string) => ({ ctrl: 'Strg', shift: 'Umschalt', space: 'Leertaste', enter: 'Enter' })[k]!
  expect(caps('mod+k', false, name)).toEqual(['Strg', 'K'])
  expect(caps('mod+k', true, name)).toEqual(['⌘', 'K'])
  expect(caps('shift+ArrowDown', false, name)).toEqual(['Umschalt', '↓'])
  expect(caps(' ', false, name)).toEqual(['Leertaste'])
})
