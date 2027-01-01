// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { ref } from 'vue'

export interface Toast {
  id: number
  kind: 'ok' | 'error' | 'info'
  text: string
  detail?: string
}

export const useToasts = defineStore('toasts', () => {
  const items = ref<Toast[]>([])
  let n = 0
  function push(kind: Toast['kind'], text: string, detail?: string, ms = 5000) {
    const id = ++n
    items.value.push({ id, kind, text, detail })
    if (items.value.length > 4) items.value.shift()
    setTimeout(() => dismiss(id), kind === 'error' ? ms * 1.6 : ms)
  }
  const dismiss = (id: number) => {
    items.value = items.value.filter((t) => t.id !== id)
  }
  return {
    items,
    push,
    dismiss,
    ok: (t: string, d?: string) => push('ok', t, d),
    error: (t: string, d?: string) => push('error', t, d),
    info: (t: string, d?: string) => push('info', t, d),
  }
})
