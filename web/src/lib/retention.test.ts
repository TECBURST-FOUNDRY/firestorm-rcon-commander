// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { expect, it } from 'vitest'
import { readRetention } from './retention'

it('reads the days as a text and as the number that a number field gives', () => {
  expect(['0', ' 30 ', 30, 0, 3650].map(readRetention)).toEqual([0, 30, 30, 0, 3650])
  expect(['', 3651, -1, 1.5, '1e3', 'abc'].map(readRetention)).toEqual([null, null, null, null, null, null])
})
