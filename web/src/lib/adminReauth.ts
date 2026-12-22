// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { useReauth } from './useReauth'

/**
 * The one re-login dialog of the admin pages (`ReauthHost` in App.vue shows it). Every handler that creates accounts
 * or access answers 428 when the session has not passed a strong check in the last five minutes; `reauthed` runs the
 * call, asks through the dialog on 428 and repeats the very same call, so the form it came from keeps its input.
 */
export const adminReauth = useReauth()

/** `{ value }` of the call, or undefined when the check was cancelled (a call that returns nothing has no other tell). */
export async function reauthed<T>(fn: () => Promise<T>): Promise<{ value: T } | undefined> {
  return adminReauth.guarded(async () => ({ value: await fn() }))
}
