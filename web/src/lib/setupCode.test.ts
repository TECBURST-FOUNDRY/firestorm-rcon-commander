// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { codeFromHash, heldSetupCode, takeSetupCode } from './setupCode'

describe('setup code in the address', () => {
  it('reads a code and nothing else', () => {
    expect(codeFromHash('#code=ABCDE-FGHJK-MNPQR-STUVW')).toBe('ABCDE-FGHJK-MNPQR-STUVW')
    expect(codeFromHash('#code=')).toBe('')
    expect(codeFromHash('#other=1')).toBe('')
    expect(codeFromHash('#code=<script>')).toBe('')
    expect(codeFromHash('')).toBe('')
  })

  it('takes the code out of the address at once, keeping the history state', () => {
    const calls: unknown[][] = []
    const state = { position: 3 }
    takeSetupCode({ pathname: '/setup', search: '', hash: '#code=ABCDE-FGHJK' }, {
      state,
      replaceState: (...a: unknown[]) => {
        calls.push(a)
      },
    } as never)
    expect(calls).toEqual([[state, '', '/setup']])
    expect(heldSetupCode()).toBe('ABCDE-FGHJK')
    expect(heldSetupCode()).toBe('') // once
  })

  it('leaves other pages alone', () => {
    const calls: unknown[][] = []
    takeSetupCode({ pathname: '/login', search: '', hash: '#code=ABCDE-FGHJK' }, {
      state: null,
      replaceState: (...a: unknown[]) => {
        calls.push(a)
      },
    } as never)
    expect(calls).toEqual([])
    expect(heldSetupCode()).toBe('')
  })
})
