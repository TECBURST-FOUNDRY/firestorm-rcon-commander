// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// "Back" closes the open sheet or dialog and stays on the page. Without this the phone's back gesture leaves the page
// under the sheet. Dialog.vue reports itself here; no history entry is added, so nothing has to be taken back on close.
import type { Router } from 'vue-router'

const open: { close: () => void; el?: HTMLElement }[] = []
const watchers = new Set<() => void>()
const changed = () => watchers.forEach((f) => f())

/** Called when a dialog opens; the returned function is called when it is gone. `el`: the dialog element (for what must show above it). */
export function dialogOpened(close: () => void, el?: HTMLElement): () => void {
  const me = { close, el }
  open.push(me)
  changed()
  return () => {
    const i = open.indexOf(me)
    if (i >= 0) {
      open.splice(i, 1)
      changed()
    }
  }
}

/** The dialog opened last: the one on top. A modal dialog makes the rest of the page inert, so what must be seen and heard meanwhile goes inside it. */
export function topDialog(): HTMLElement | undefined {
  for (let i = open.length - 1; i >= 0; i--) if (open[i]!.el) return open[i]!.el
  return undefined
}

/** Be told when a dialog opens or goes; returns the function that stops it. */
export function onDialogsChange(fn: () => void): () => void {
  watchers.add(fn)
  return () => {
    watchers.delete(fn)
  }
}

/** Register before every other guard: a cancelled step must not trigger their work. */
export function backClosesDialog(router: Router) {
  let popped = false
  // added before the router's own listener (it starts with the first navigation), so the guard below knows what it sees
  router.options.history.listen(() => {
    popped = true
  })
  router.beforeEach(() => {
    const back = popped
    popped = false
    const top = open.at(-1)
    if (!back || !top) return
    top.close()
    return false // the router then puts the address back
  })
}
