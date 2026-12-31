// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// One action for several rows: one request after the other, each with its own answer. One that fails does not stop the
// rest, and the ones that failed are named.
export interface BulkResult<T> { ok: T[]; failed: { target: T; error: unknown }[]; /** stopped before their turn: nothing was sent */ unsent: T[] }

/** `stop`: asked before each request, the rest is `unsent`. */
export async function runBulk<T>(targets: readonly T[], send: (t: T) => Promise<unknown>, onStep: (done: number) => void = () => {}, stop: () => boolean = () => false): Promise<BulkResult<T>> {
  const out: BulkResult<T> = { ok: [], failed: [], unsent: [] }
  for (const [i, target] of targets.entries()) {
    if (stop()) { out.unsent = targets.slice(i); break }
    try { await send(target); out.ok.push(target) } catch (error) { out.failed.push({ target, error }) }
    onStep(out.ok.length + out.failed.length)
  }
  return out
}

/** How the end is told: a short message when all went well, else the dialog names the rest; without a dialog (its page is gone) a message with the numbers. */
export const bulkEnd = (r: BulkResult<unknown>, gone: boolean): 'gone' | 'ok' | 'show' => (gone ? 'gone' : r.failed.length || r.unsent.length ? 'show' : 'ok')

/** A held Enter goes on to the dialog it opened: it must not answer it. In a text of several lines it is a line break. */
export const heldEnter = (e: { key: string; repeat: boolean; target?: unknown }) => e.repeat && e.key === 'Enter' && (e.target as { tagName?: string } | null)?.tagName !== 'TEXTAREA'
