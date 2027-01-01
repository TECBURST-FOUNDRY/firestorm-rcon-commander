// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api } from '../api'
import { safeLinkUrl } from '../lib/rbacUi'

/** Facts about the commander that need no login: where its source code is offered (AGPL section 13). */
export const useMeta = defineStore('meta', () => {
  const sourceUrl = ref('')
  let asked = false
  async function load() {
    if (asked) return
    asked = true
    try {
      sourceUrl.value = safeLinkUrl((await api.health()).sourceUrl)
    } catch {
      asked = false
    }
  }
  return { sourceUrl, load }
})
