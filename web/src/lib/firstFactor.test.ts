// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { useFirstFactor } from './firstFactor'

function page(refresh?: () => Promise<void>) {
  const state = { enrol: true }
  const leave = vi.fn(async () => {})
  const f = useFirstFactor({
    enrolOnly: () => state.enrol,
    refresh:
      refresh ??
      (async () => {
        state.enrol = false
      }),
    reload: async () => {},
    leave,
  })
  return { f, state, leave }
}

describe('after the first factor', () => {
  it('shows the codes although the next request fails, and goes on once they are saved', async () => {
    let down = true
    const p = page(async () => {
      if (down) throw new Error('503')
      p.state.enrol = false
    })
    await expect(p.f.added({ recoveryCodes: ['a', 'b'] })).rejects.toThrow('503')
    expect(p.f.codes.value).toEqual(['a', 'b'])
    expect(p.f.codesOpen.value).toBe(true)
    down = false
    await p.f.closed()
    expect(p.leave).toHaveBeenCalledOnce()
  })
  it('says to sign in again when the session cannot be read after the codes either', async () => {
    const p = page(async () => {
      throw new Error('503')
    })
    await expect(p.f.added({ recoveryCodes: ['a'] })).rejects.toThrow('503')
    await p.f.closed()
    expect(p.leave).not.toHaveBeenCalled()
    expect(p.f.notices()).toEqual(['notDone_full_session'])
  })
  it('stays on the page while something is not done', async () => {
    const { f, leave } = page()
    await f.added({ recoveryCodes: ['a'], notDone: ['other_sessions'] })
    await f.closed()
    expect(leave).not.toHaveBeenCalled()
    expect(f.notices()).toEqual(['notDone_other_sessions'])
    f.done('other_sessions')
    expect(f.notices()).toEqual([])
  })
  it('does not point to buttons that need the full session', async () => {
    const { f, leave } = page(async () => {})
    await f.added({ recoveryCodes: null, notDone: ['other_sessions', 'recovery_codes', 'full_session'] })
    expect(f.notices()).toEqual(['notDone_full_session', 'later_other_sessions', 'later_recovery_codes'])
    expect(leave).not.toHaveBeenCalled()
  })
  it('goes on at once when there is nothing to show', async () => {
    const { f, leave } = page()
    await f.added({ recoveryCodes: null })
    expect(leave).toHaveBeenCalledOnce()
  })
})
