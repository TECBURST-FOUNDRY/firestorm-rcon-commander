// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { listboxKey, typeahead, typeaheadMatch, TYPEAHEAD_MS } from './listbox'

const closed = { active: 2, count: 13, open: false }
const open = (active: number) => ({ active, count: 13, open: true })

describe('listboxKey', () => {
  it('opens from the button with arrows, Enter and Space; Home/End open on the ends', () => {
    for (const k of ['ArrowDown', 'ArrowUp', 'Enter', ' ']) expect(listboxKey(k, closed)).toEqual({ type: 'open' })
    expect(listboxKey('Home', closed)).toEqual({ type: 'open', active: 0 })
    expect(listboxKey('End', closed)).toEqual({ type: 'open', active: 12 })
  })
  it('moves with arrows and stops at the ends', () => {
    expect(listboxKey('ArrowDown', open(2))).toEqual({ type: 'move', active: 3 })
    expect(listboxKey('ArrowUp', open(2))).toEqual({ type: 'move', active: 1 })
    expect(listboxKey('ArrowUp', open(0))).toEqual({ type: 'move', active: 0 })
    expect(listboxKey('ArrowDown', open(12))).toEqual({ type: 'move', active: 12 })
  })
  it('Home and End jump', () => {
    expect(listboxKey('Home', open(5))).toEqual({ type: 'move', active: 0 })
    expect(listboxKey('End', open(5))).toEqual({ type: 'move', active: 12 })
  })
  it('Enter and Space select the highlighted option', () => {
    expect(listboxKey('Enter', open(4))).toEqual({ type: 'select', active: 4 })
    expect(listboxKey(' ', open(4))).toEqual({ type: 'select', active: 4 })
  })
  it('Escape and Tab close', () => {
    expect(listboxKey('Escape', open(4))).toEqual({ type: 'close' })
    expect(listboxKey('Tab', open(4))).toEqual({ type: 'close' })
  })
  it('printable keys type ahead; shortcuts with modifiers are ignored', () => {
    expect(listboxKey('d', open(0))).toEqual({ type: 'typeahead', char: 'd' })
    expect(listboxKey('d', open(0), true)).toEqual({ type: 'none' })
    expect(listboxKey('F5', open(0))).toEqual({ type: 'none' })
  })
})

describe('type-ahead', () => {
  const labels = [
    ['English', 'en'],
    ['Deutsch', 'de'],
    ['Français', 'fr'],
    ['Polski', 'pl'],
    ['Português (Brasil)', 'pt-BR'],
    ['Русский', 'ru'],
    ['日本語', 'ja'],
  ]
  it('builds a prefix and forgets it after the timeout', () => {
    expect(typeahead('', 0, 'p', 100)).toBe('p')
    expect(typeahead('p', 100, 'o', 200)).toBe('po')
    expect(typeahead('po', 200, 'x', 200 + TYPEAHEAD_MS + 1)).toBe('x')
  })
  it('matches by native name prefix', () => expect(typeaheadMatch(labels, 0, 'fr')).toBe(2))
  it('matches non-Latin names by their code', () => {
    expect(typeaheadMatch(labels, 0, 'ru')).toBe(5)
    expect(typeaheadMatch(labels, 0, 'ja')).toBe(6)
  })
  it('longer prefixes narrow: "pol" is Polski, "por" is Português', () => {
    expect(typeaheadMatch(labels, 0, 'pol')).toBe(3)
    expect(typeaheadMatch(labels, 0, 'por')).toBe(4)
  })
  it('one letter cycles through the options that start with it', () => {
    expect(typeaheadMatch(labels, 3, 'p')).toBe(4)
    expect(typeaheadMatch(labels, 4, 'p')).toBe(3)
    expect(typeaheadMatch(labels, 3, 'pp')).toBe(4)
  })
  it('returns -1 without a match', () => expect(typeaheadMatch(labels, 0, 'zz')).toBe(-1))
})
