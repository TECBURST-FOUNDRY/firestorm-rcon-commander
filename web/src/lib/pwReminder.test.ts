// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { dismissReminder, isReminderDismissed, reminderKey } from './pwReminder'

const memory = () => {
  const m = new Map<string, string>()
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) }
}

describe('initial-password banner dismissal', () => {
  it('is shown until dismissed, and the choice is per user', () => {
    const s = memory()
    expect(isReminderDismissed(s, 'u_a')).toBe(false)
    expect(dismissReminder(s, 'u_a')).toBe(true)
    expect(isReminderDismissed(s, 'u_a')).toBe(true)
    expect(isReminderDismissed(s, 'u_b')).toBe(false)
    expect(reminderKey('u_a')).not.toBe(reminderKey('u_b'))
  })
  it('survives a storage that throws or is missing', () => {
    const broken = {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('denied')
      },
    }
    expect(isReminderDismissed(broken, 'u_a')).toBe(false)
    expect(dismissReminder(broken, 'u_a')).toBe(false)
    expect(isReminderDismissed(null, 'u_a')).toBe(false)
    expect(dismissReminder(null, 'u_a')).toBe(false)
  })
  it('needs a user id', () => {
    const s = memory()
    expect(dismissReminder(s, '')).toBe(false)
    expect(isReminderDismissed(s, '')).toBe(false)
  })
})
