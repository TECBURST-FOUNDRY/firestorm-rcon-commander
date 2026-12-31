// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { expect, it } from 'vitest'
import { place } from './place'

const win = { width: 1000, height: 600 }
const box = { width: 200, height: 100 }
const at = (left: number, top: number) => ({ left, top, right: left + 40, bottom: top + 40 })

it('goes below or above, and to the other side without room', () => {
  expect(place(at(100, 100), box, win, 'below')).toEqual({ left: 100, top: 146 })
  expect(place(at(100, 550), box, win, 'below').top).toBe(444)
  expect(place(at(100, 20), box, win, 'above').top).toBe(66)
})
it('stays inside the window', () => {
  expect(place(at(950, 100), box, win, 'below').left).toBe(792)
  expect(place(at(0, 580), box, win, 'end').top).toBe(492)
})
it('follows the writing direction', () => {
  expect(place(at(500, 100), box, win, 'end').left).toBe(546)
  expect(place(at(500, 100), box, win, 'end', true).left).toBe(294)
  expect(place(at(500, 100), box, win, 'below', true).left).toBe(340)
})
