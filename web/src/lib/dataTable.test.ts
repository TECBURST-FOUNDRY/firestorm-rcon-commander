// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { allState, ariaSort, keepSelection, menuKey, NOTHING, rangeTo, rowAfterChange, selectionOf, sortAfterClick, tableKey, toggleAll, toggleRow, visibleColumns, type Selection } from './dataTable'

const order = ['a', 'b', 'c', 'd', 'e']
const ids = (s: Selection) => [...s.ids].sort().join('')

describe('sort', () => {
  const natural = (k: 'name' | 'score') => (k === 'name' ? 'asc' as const : 'desc' as const)
  it('flips the same column and starts another at its natural direction', () => {
    expect(sortAfterClick({ key: 'score', dir: 'desc' }, 'score', natural)).toEqual({ key: 'score', dir: 'asc' })
    expect(sortAfterClick({ key: 'score', dir: 'asc' }, 'name', natural)).toEqual({ key: 'name', dir: 'asc' })
    expect(sortAfterClick({ key: 'name', dir: 'asc' }, 'score', natural)).toEqual({ key: 'score', dir: 'desc' })
  })
  it('tells screen readers the direction, on the sorted column only', () => {
    expect(ariaSort({ key: 'a', dir: 'asc' }, 'a')).toBe('ascending')
    expect(ariaSort({ key: 'a', dir: 'desc' }, 'a')).toBe('descending')
    expect(ariaSort({ key: 'a', dir: 'desc' }, 'b')).toBe('none')
  })
})

describe('selection', () => {
  it('toggles one row', () => {
    const s = toggleRow(NOTHING, 'b')
    expect(ids(s)).toBe('b')
    expect(ids(toggleRow(s, 'b'))).toBe('')
    expect(ids(NOTHING)).toBe('')
  })
  it('selects a range from the last picked row, in both directions, and keeps the anchor', () => {
    const s = rangeTo(toggleRow(NOTHING, 'c'), order, 'e')
    expect(ids(s)).toBe('cde')
    expect(ids(rangeTo(s, order, 'a'))).toBe('abc')
    expect(rangeTo(s, order, 'a').anchor).toBe('c')
  })
  it('lets rows go again when a range gets shorter, but not the ones selected before it', () => {
    const s = rangeTo(toggleRow(toggleRow(NOTHING, 'a'), 'c'), order, 'e')
    expect(ids(s)).toBe('acde')
    expect(ids(rangeTo(s, order, 'd'))).toBe('acd')
  })
  it('starts at the row of the keyboard when nothing was picked yet', () => {
    expect(ids(rangeTo(NOTHING, order, 'c', 'b'))).toBe('bc')
  })
  it('goes by the order shown now, not by the one when the range began', () => {
    const s = toggleRow(NOTHING, 'a')
    expect(ids(rangeTo(s, ['e', 'a', 'd', 'b', 'c'], 'd'))).toBe('ad')
  })
  it('takes a single row when the anchor is gone', () => {
    expect(ids(rangeTo(selectionOf([], 'x'), order, 'd'))).toBe('d')
    expect(ids(rangeTo(NOTHING, order, 'd'))).toBe('d')
    expect(rangeTo(NOTHING, order, 'x')).toBe(NOTHING)
  })
  it('selects and clears the rows shown and leaves the others', () => {
    const other = toggleRow(NOTHING, 'z')
    const all = toggleAll(other, order)
    expect(ids(all)).toBe('abcdez')
    expect(allState(all, order)).toBe('all')
    expect(ids(toggleAll(all, order))).toBe('z')
    expect(allState(toggleRow(NOTHING, 'a'), order)).toBe('some')
    expect(allState(NOTHING, order)).toBe('none')
  })
  it('drops a row that left and a key that is somebody else now', () => {
    const live = new Map([['1', 'Ann'], ['2', 'Carl'], ['3', 'Dora']])
    const kept = keepSelection(['1', '2', '3', '4'], new Map([['1', 'Ann'], ['2', 'Bob'], ['4', 'Eve']]), live)
    expect([...kept.ids]).toEqual(['1', '3'])
    // the one that came from a link is remembered from now on
    expect([...keepSelection(kept.ids, kept.known, new Map([['1', 'Ann'], ['3', 'Fred']])).ids]).toEqual(['1'])
  })
})

describe('keyboard', () => {
  const key = (k: string, at = 2, mods = {}) => tableKey({ key: k, ...mods }, at, 5, 3)
  it('moves and stops at the ends', () => {
    expect(key('ArrowDown')).toEqual({ type: 'move', to: 3, extend: false })
    expect(key('ArrowUp', 0)).toEqual({ type: 'move', to: 0, extend: false })
    expect(key('ArrowDown', 4)).toEqual({ type: 'move', to: 4, extend: false })
    expect(key('PageDown')).toEqual({ type: 'move', to: 4, extend: false })
    expect(key('Home')).toEqual({ type: 'move', to: 0, extend: false })
    expect(key('End')).toEqual({ type: 'move', to: 4, extend: false })
  })
  it('extends the selection with Shift', () => expect(key('ArrowDown', 1, { shiftKey: true })).toEqual({ type: 'move', to: 2, extend: true }))
  it('opens, selects, selects all, opens the menu', () => {
    expect(key('Enter').type).toBe('open')
    expect(key(' ').type).toBe('toggle')
    expect(key('a', 0, { ctrlKey: true }).type).toBe('all')
    expect(key('a', 0, { metaKey: true }).type).toBe('all')
    expect(key('F10', 0, { shiftKey: true }).type).toBe('menu')
    expect(key('ContextMenu').type).toBe('menu')
  })
  it('leaves everything else to the browser', () => {
    for (const [k, m] of [['F10', {}], ['a', {}], ['ArrowDown', { ctrlKey: true }], ['ArrowDown', { altKey: true }], ['Tab', {}]] as const) expect(key(k, 1, m).type).toBe('none')
    expect(tableKey({ key: 'ArrowDown' }, 0, 0).type).toBe('none')
  })
  it('stays on the row when the list is sorted anew and goes to the next one when the row left', () => {
    expect(rowAfterChange('b', order, ['e', 'b', 'a'])).toBe('b')
    expect(rowAfterChange('b', order, ['a', 'c', 'd'])).toBe('c')
    expect(rowAfterChange('e', order, ['a', 'b'])).toBe('b')
    expect(rowAfterChange(null, [], order)).toBe('a')
    expect(rowAfterChange('a', order, [])).toBeNull()
  })
  it('goes round in a menu and passes over what is off', () => {
    const items = [{}, { disabled: true }, {}]
    expect(menuKey('ArrowDown', 0, items)).toBe(2)
    expect(menuKey('ArrowDown', 2, items)).toBe(0)
    expect(menuKey('ArrowUp', 0, items)).toBe(2)
    expect(menuKey('ArrowUp', -1, items)).toBe(2)
    expect(menuKey('End', 0, items)).toBe(2)
    expect(menuKey('x', 0, items)).toBe(-1)
    expect(menuKey('ArrowDown', 0, [{ disabled: true }])).toBe(-1)
  })
})

it('hides the less important columns when the table gets narrow', () => {
  const cols = [{ key: 'name', label: '' }, { key: 'ip', label: '', from: 800 }]
  expect(visibleColumns(cols, 799).map((c) => c.key)).toEqual(['name'])
  expect(visibleColumns(cols, 800)).toHaveLength(2)
})
