// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { ApiError } from '../api'
import { adminReauth, reauthed } from './adminReauth'

const stale = () => new ApiError(428, 'reauth_required', { method: 'password' })

describe('reauthed', () => {
  it('asks on 428 and repeats the same call, with its result', async () => {
    let calls = 0
    const p = reauthed(async () => {
      calls++
      if (calls === 1) throw stale()
      return 'made'
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(adminReauth.state.open).toBe(true)
    expect(adminReauth.state.method).toBe('password')
    adminReauth.done(true)
    expect(await p).toEqual({ value: 'made' })
    expect(calls).toBe(2)
    expect(adminReauth.state.open).toBe(false)
  })
  it('stops when the check is cancelled, also for a call that returns nothing', async () => {
    let calls = 0
    const p = reauthed(async () => {
      calls++
      throw stale()
    })
    await Promise.resolve()
    await Promise.resolve()
    adminReauth.done(false)
    expect(await p).toBeUndefined()
    expect(calls).toBe(1)
    expect(await reauthed(async () => undefined)).toEqual({ value: undefined })
  })
  it('passes every other error on', async () => {
    await expect(
      reauthed(async () => {
        throw new ApiError(403, 'forbidden')
      }),
    ).rejects.toThrow('forbidden')
  })
})
