// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { topDialog } from './openDialogs'

/** What copying needs from the page; the browser's by default, a stand-in in the tests. */
export interface CopyEnv {
  clipboard?: { writeText(text: string): Promise<void> }
  document: Pick<Document, 'createElement' | 'execCommand' | 'getSelection' | 'activeElement' | 'body'>
  /** where a helper element goes: inside the open dialog, if there is one (a modal dialog makes the rest of the page inert, so a selection there cannot be copied) */
  host: () => Element | undefined
}

const browser = (): CopyEnv => ({
  clipboard: typeof navigator === 'undefined' ? undefined : navigator.clipboard,
  document,
  host: () => topDialog(),
})

/**
 * Put text on the clipboard. The clipboard API exists only over HTTPS or on localhost, and a panel on the home network
 * runs on plain http: then a temporary selection and `execCommand('copy')` do it, also inside an open dialog.
 * False when neither worked: the caller selects the text itself and says so (`sensitive.copyManual`).
 */
export async function copyText(text: string, env: CopyEnv = browser()): Promise<boolean> {
  if (env.clipboard) {
    try {
      await env.clipboard.writeText(text)
      return true
    } catch {
      /* no permission: the fallback may still work */
    }
  }
  return legacyCopy(text, env)
}

function legacyCopy(text: string, env: CopyEnv): boolean {
  const doc = env.document
  const keep = doc.activeElement as HTMLElement | null
  const host = (keep?.closest?.('dialog') as Element | null) ?? env.host() ?? doc.body
  const ta = doc.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.setAttribute('aria-hidden', 'true')
  // out of sight, not display:none (that cannot be selected); 16 px so that iOS does not zoom in
  Object.assign(ta.style, {
    position: 'fixed',
    top: '0',
    left: '0',
    width: '1px',
    height: '1px',
    opacity: '0',
    fontSize: '16px',
    pointerEvents: 'none',
  })
  const sel = doc.getSelection()
  const saved = sel && sel.rangeCount ? sel.getRangeAt(0) : null
  let ok: boolean
  try {
    host.appendChild(ta)
    ta.focus({ preventScroll: true } as FocusOptions)
    ta.select()
    ta.setSelectionRange(0, text.length)
    ok = doc.execCommand('copy')
  } catch {
    ok = false
  } finally {
    ta.remove()
    if (saved && sel) {
      sel.removeAllRanges()
      sel.addRange(saved)
    }
    try {
      keep?.focus?.({ preventScroll: true } as FocusOptions)
    } catch {
      /* gone */
    }
  }
  return ok
}

/** Select the contents of an element, so that the person can copy by hand. */
export function selectContents(
  el: Element | null | undefined,
  doc: Pick<Document, 'createRange' | 'getSelection'> = document,
) {
  if (!el) return
  const r = doc.createRange()
  r.selectNodeContents(el)
  const s = doc.getSelection()
  s?.removeAllRanges()
  s?.addRange(r)
}
