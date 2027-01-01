// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { ref } from 'vue'
import { writing } from '../api/http'
import { topDialog } from '../lib/openDialogs'
import { browserDeps, isNewerBuild, nothingToLose, RELOAD_GAP_MS, RELOAD_KEY } from '../lib/staleBuild'

/** A page that stays open across an update of the commander keeps running the old program. This notices it and loads the new one. */
export const useBuild = defineStore('build', () => {
  /** the server has a newer program than this page, and the page could not simply be loaded anew */
  const updated = ref(false)
  let asking = false
  async function check() {
    if (updated.value || asking) return
    asking = true
    const d = browserDeps()
    try {
      if (!(await isNewerBuild(d))) return
      const last = Number(d.storage.getItem(RELOAD_KEY) ?? 0)
      if (nothingToLose(document, !!topDialog() || writing()) && !(last && d.now() - last < RELOAD_GAP_MS)) {
        d.storage.setItem(RELOAD_KEY, String(d.now()))
        location.reload()
        return
      }
      updated.value = true
    } finally {
      asking = false
    }
  }
  return { updated, check, reload: () => location.reload() }
})
