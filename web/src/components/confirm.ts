// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { reactive } from 'vue'

export interface ConfirmOptions {
  title: string
  body?: string
  confirmLabel: string
  danger?: boolean
  /** For the second of two questions: the focus is on Cancel and the button waits a second, so a double click or a held Enter does not answer both. */
  careful?: boolean
}
export const CAREFUL_MS = 1000
export const confirmState = reactive<{
  open: boolean
  opts: ConfirmOptions | null
  resolve: ((v: boolean) => void) | null
}>({
  open: false,
  opts: null,
  resolve: null,
})
export function confirm(opts: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    confirmState.resolve?.(false) // a question that is replaced is not answered with yes
    confirmState.opts = opts
    confirmState.resolve = resolve
    confirmState.open = true
  })
}
/** Two questions one after the other; true only when both were answered with yes. */
export async function confirmTwice(first: ConfirmOptions, second: ConfirmOptions): Promise<boolean> {
  if (!(await confirm(first))) return false
  await new Promise((r) => setTimeout(r, 0)) // the first dialog closes, so the second one opens anew and is read out
  return confirm({ ...second, careful: true })
}
