// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

const CONSOLE_PREFIX = 'panel.console.'

/** sessionStorage key of one server's console history. */
export const consoleHistoryKey = (serverId: string) => `${CONSOLE_PREFIX}${serverId}`

/** Remove what a signed-in session left in the browser (console history); on logout and on 401. */
export function clearSessionData(
  storage: Pick<Storage, 'length' | 'key' | 'removeItem'> | undefined = globalThis.sessionStorage,
) {
  if (!storage) return
  try {
    const keys: string[] = []
    for (let i = 0; i < storage.length; i++) {
      const k = storage.key(i)
      if (k?.startsWith(CONSOLE_PREFIX)) keys.push(k)
    }
    for (const k of keys) storage.removeItem(k)
  } catch {
    /* storage unavailable */
  }
}
