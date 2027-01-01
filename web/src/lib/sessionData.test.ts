// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { clearSessionData, consoleHistoryKey } from './sessionData'

function fakeStorage(init: Record<string, string>) {
  const m = new Map(Object.entries(init))
  return {
    get length() {
      return m.size
    },
    key: (i: number) => [...m.keys()][i] ?? null,
    removeItem: (k: string) => {
      m.delete(k)
    },
    keys: () => [...m.keys()],
  }
}

describe('clearSessionData', () => {
  it('removes console histories and nothing else', () => {
    const s = fakeStorage({ [consoleHistoryKey('a')]: '[]', [consoleHistoryKey('b')]: '[]', other: '1' })
    clearSessionData(s)
    expect(s.keys()).toEqual(['other'])
  })
  it('does not throw without storage', () => {
    expect(() => clearSessionData(undefined)).not.toThrow()
  })
})
