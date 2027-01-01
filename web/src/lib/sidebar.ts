// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { ref, watch } from 'vue'

const KEY = 'panel.sidebar'
/** The user's choice for windows with room for texts; remembered in this browser. */
export const sidebarCollapsed = ref(
  (() => {
    try {
      return localStorage.getItem(KEY) === 'rail'
    } catch {
      return false
    }
  })(),
)
watch(sidebarCollapsed, (v) => {
  try {
    localStorage.setItem(KEY, v ? 'rail' : 'full')
  } catch {
    /* private mode */
  }
})
