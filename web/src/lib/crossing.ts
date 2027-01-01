// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The window crosses the width of the desktop layout: the phone's list and the table are two components, and what was
// searched and filtered in one goes on in the other. The page number needs that: it is one of the filtered list.
import { nextTick, shallowRef, watch, type Ref } from 'vue'

/**
 * `take`: the table's state into the phone's fields (the table is still there), and load. `give`: the phone's state, for the
 * table that comes. It is handed over as `start`, for a moment only: a table opened later begins with the address.
 */
export function useCrossing<S>(wide: Readonly<Ref<boolean>>, o: { take: () => void; give: () => S }) {
  const start = shallowRef<S>()
  let taking = false
  watch(wide, (v) => {
    if (v) start.value = o.give()
    else {
      taking = true
      o.take()
    }
    void nextTick(() => {
      start.value = undefined
      taking = false
    })
  })
  return {
    start,
    /** The phone's fields change, but nobody typed: the table is shown, or its state is just being taken over. */
    quiet: () => wide.value || taking,
  }
}
