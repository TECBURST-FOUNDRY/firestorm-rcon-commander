// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { reactive } from 'vue'

export interface ConfirmOptions {
  title: string
  body?: string
  confirmLabel: string
  danger?: boolean
}
export const confirmState = reactive<{ open: boolean; opts: ConfirmOptions | null; resolve: ((v: boolean) => void) | null }>({
  open: false, opts: null, resolve: null,
})
export function confirm(opts: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    confirmState.opts = opts
    confirmState.resolve = resolve
    confirmState.open = true
  })
}
