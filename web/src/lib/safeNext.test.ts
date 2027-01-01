// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { safeNext } from './safeNext'

describe('safeNext', () => {
  it('keeps same-origin paths', () => {
    expect(safeNext('/servers/a?x=1#y')).toBe('/servers/a?x=1#y')
    expect(safeNext('/')).toBe('/')
  })
  it('rejects everything that can leave the origin', () => {
    for (const v of [
      '//evil.example',
      '/\\evil.example',
      'https://evil.example',
      'javascript:1',
      '',
      undefined,
      ['/a'],
      null,
    ]) {
      expect(safeNext(v)).toBe('/')
    }
  })
})
