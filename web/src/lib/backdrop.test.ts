// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { backdropGesture } from './backdrop'

describe('backdropGesture', () => {
  it('closes on a tap on the backdrop', () => {
    const g = backdropGesture()
    g.down(true)
    g.up(true)
    expect(g.click(true)).toBe(true)
  })
  it('does not close when text is selected inside and the mouse is let go outside (the click lands on the dialog)', () => {
    const g = backdropGesture()
    g.down(false)
    g.up(true)
    expect(g.click(true)).toBe(false)
  })
  it('does not close when the press began on the backdrop and ended on the content', () => {
    const g = backdropGesture()
    g.down(true)
    g.up(false)
    expect(g.click(true)).toBe(false)
  })
  it('does not close on a click without a press (a script, the keyboard)', () => {
    expect(backdropGesture().click(true)).toBe(false)
  })
  it('forgets the press after every click', () => {
    const g = backdropGesture()
    g.down(true)
    g.up(true)
    g.click(true)
    expect(g.click(true)).toBe(false)
  })
})
