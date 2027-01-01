// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { byteLength, offsetOf, placeOf } from './configText'

describe('offsetOf', () => {
  const text = 'version: 1\nroles:\n  - name: x\n'
  it('maps line and column (1-based) to an offset', () => {
    expect(offsetOf(text, 1, 1)).toBe(0)
    expect(offsetOf(text, 2, 1)).toBe(11)

    expect(text.slice(offsetOf(text, 3, 5), offsetOf(text, 3, 5) + 6)).toBe('name: ')
  })
  it('counts a CRLF as one line break', () => {
    const t = 'a: 1\r\nb: 2\r\nc: 3'
    expect(t[offsetOf(t, 2, 1)]).toBe('b')
    expect(t[offsetOf(t, 3, 4)]).toBe('3')
  })
  it('clamps to the line and to the text', () => {
    expect(offsetOf('ab\ncd', 1, 99)).toBe(2)
    expect(offsetOf('ab\ncd', 9, 1)).toBe(5)
    expect(offsetOf('ab', 0, 0)).toBe(0)
    expect(offsetOf('', 3, 3)).toBe(0)
  })
})

describe('placeOf', () => {
  it('gives line:column, or nothing without a line', () => {
    expect(placeOf({ line: 4, column: 9 })).toBe('4:9')
    expect(placeOf({ line: 4, column: 0 })).toBe('4:1')
    expect(placeOf({ line: 0, column: 0 })).toBe('')
  })
})

describe('byteLength', () => {
  it('counts UTF-8 bytes', () => {
    expect(byteLength('aä€')).toBe(1 + 2 + 3)
  })
})
