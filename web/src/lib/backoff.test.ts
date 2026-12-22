// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { retryDelay } from './backoff'

describe('retryDelay', () => {
  it('doubles and stops at 30 seconds', () => {
    expect([0, 1, 2, 3, 4, 5, 50].map(retryDelay)).toEqual([3, 6, 12, 24, 30, 30, 30])
  })
})
