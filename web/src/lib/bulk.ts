// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// One action for several rows: one request after the other, each with its own answer. One that fails does not stop the
// rest, and the ones that failed are named.
export interface BulkResult<T> { ok: T[]; failed: { target: T; error: unknown }[] }

/** `stop`: asked before each request; the ones not sent are in neither list. */
export async function runBulk<T>(targets: readonly T[], send: (t: T) => Promise<unknown>, onStep: (done: number) => void = () => {}, stop: () => boolean = () => false): Promise<BulkResult<T>> {
  const out: BulkResult<T> = { ok: [], failed: [] }
  for (const target of targets) {
    if (stop()) break
    try { await send(target); out.ok.push(target) } catch (error) { out.failed.push({ target, error }) }
    onStep(out.ok.length + out.failed.length)
  }
  return out
}
