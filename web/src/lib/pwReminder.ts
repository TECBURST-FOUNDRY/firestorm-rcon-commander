// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// "You are still using the generated initial password": the banner can be closed per browser and user. The choice is
// kept in localStorage under the user's id; the server clears the flag itself when the password changes.

export const reminderKey = (userId: string) => `panel.pwBannerDismissed.${userId}`

type Store = Pick<Storage, 'getItem' | 'setItem'>

export function isReminderDismissed(store: Store | null, userId: string): boolean {
  if (!store || !userId) return false
  try {
    return store.getItem(reminderKey(userId)) === '1'
  } catch {
    return false
  }
}

/** Remember the dismissal; false when the browser refuses to store it (the banner then stays hidden only until reload). */
export function dismissReminder(store: Store | null, userId: string): boolean {
  if (!store || !userId) return false
  try {
    store.setItem(reminderKey(userId), '1')
    return true
  } catch {
    return false
  }
}

export const browserStore = (): Store | null => {
  try {
    return localStorage
  } catch {
    return null
  }
}
