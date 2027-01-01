// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { confirm, confirmState, confirmTwice } from './confirm'

const answer = (v: boolean) => {
  confirmState.open = false
  const r = confirmState.resolve
  confirmState.resolve = null
  r?.(v)
}
const soon = () => new Promise((r) => setTimeout(r, 5))
/** The second question opens a moment after the answer to the first: how long that is depends on the computer. */
const second = () => vi.waitFor(() => expect(confirmState.open).toBe(true))
const one = { title: 'one', confirmLabel: 'go' }
const two = { title: 'two', confirmLabel: 'really' }

describe('confirmTwice', () => {
  it('is true only after both questions, and the second one is the careful one', async () => {
    const p = confirmTwice(one, two)
    expect(confirmState.opts).toEqual(one)
    answer(true)
    await second()
    expect(confirmState.open).toBe(true)
    expect(confirmState.opts).toEqual({ ...two, careful: true })
    answer(true)
    expect(await p).toBe(true)
  })
  it('stops at the first no and does not ask again', async () => {
    const p = confirmTwice(one, two)
    answer(false)
    expect(await p).toBe(false)
    await soon()
    expect(confirmState.open).toBe(false)
  })
  it('a no to the second question is a no', async () => {
    const p = confirmTwice(one, two)
    answer(true)
    await second()
    answer(false)
    expect(await p).toBe(false)
  })
  it('a question that another one replaces counts as no', async () => {
    const p = confirm(one)
    const q = confirm(two)
    expect(await p).toBe(false)
    answer(true)
    expect(await q).toBe(true)
  })
})
