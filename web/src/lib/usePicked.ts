// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Phone lists: a row has no buttons of its own; tapping it picks the item and one sheet below the list shows its details
// and actions. `open` goes with a <Dialog v-model>.
import { computed, shallowRef } from 'vue'

export function usePicked<T>() {
  const item = shallowRef<T | null>(null)
  const open = computed({
    get: () => item.value !== null,
    set: (v) => {
      if (!v) item.value = null
    },
  })
  /** Closes the sheet, then runs the action: a confirm or a form opens on the page, not on top of the sheet. */
  function then(act: (x: T) => unknown) {
    const x = item.value
    item.value = null
    if (x !== null) void act(x)
  }
  return { item, open, then }
}
