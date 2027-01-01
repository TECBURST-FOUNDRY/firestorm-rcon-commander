// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// One action for several rows: one request after the other, each with its own answer. One that fails does not stop the
// rest, and the ones that failed are named.
export interface BulkResult<T> {
  ok: T[]
  failed: { target: T; error: unknown }[]
  /** stopped before their turn: nothing was sent */ unsent: T[]
}

/** Thrown by a sender that found out before its request that the run was stopped: this one is `unsent` too. */
export class NotSent extends Error {}

/** `stop`: asked before each target, the rest is `unsent`. A sender that asks something first gets it too, and asks it again right before its request. */
export async function runBulk<T>(
  targets: readonly T[],
  send: (t: T, stopped: () => boolean) => Promise<unknown>,
  onStep: (done: number) => void = () => {},
  stop: () => boolean = () => false,
): Promise<BulkResult<T>> {
  const out: BulkResult<T> = { ok: [], failed: [], unsent: [] }
  for (const [i, target] of targets.entries()) {
    if (stop()) {
      out.unsent = targets.slice(i)
      break
    }
    try {
      await send(target, stop)
      out.ok.push(target)
    } catch (error) {
      if (error instanceof NotSent) {
        out.unsent = targets.slice(i)
        break
      }
      out.failed.push({ target, error })
    }
    onStep(out.ok.length + out.failed.length)
  }
  return out
}

/** How the end is told: a short message when all went well, else the dialog names the rest; without a dialog (its page is gone) a message with the numbers. */
export const bulkEnd = (r: BulkResult<unknown>, gone: boolean): 'gone' | 'ok' | 'show' =>
  gone ? 'gone' : r.failed.length || r.unsent.length ? 'show' : 'ok'

/** A run as the user sees it: closing asks it to stop first; closing again leaves it, even if the request on its way never ends. */
export interface BulkJob {
  stopped: boolean
  hidden: boolean
}
export function closeJob(job: BulkJob) {
  if (job.stopped) job.hidden = true
  else job.stopped = true
}

/** The second click of a double click, on a button: the dialog the first one opened may have its button right there. */
export const secondClick = (e: { detail: number; target?: unknown }) =>
  e.detail > 1 && !!(e.target as Element | null)?.closest?.('button')
/** For a dialog that must not be answered that way (`@click.capture`). */
export const dropSecondClick = (e: MouseEvent) => {
  if (secondClick(e)) {
    e.preventDefault()
    e.stopImmediatePropagation()
  }
}

/** A held Enter goes on to the dialog it opened: it must not answer it. In a text of several lines it is a line break. */
export const heldEnter = (e: { key: string; repeat: boolean; target?: unknown }) =>
  e.repeat && e.key === 'Enter' && (e.target as { tagName?: string } | null)?.tagName !== 'TEXTAREA'

/** Of the rows shown: which picked ones an action is sent for, and how many picked ones it leaves out. */
export function targetsOf<E extends { of: unknown }>(
  shown: readonly E[],
  isPicked: (e: E) => boolean,
  may: (x: E['of']) => boolean,
): { targets: E['of'][]; leftOut: number } {
  const picked = shown.filter(isPicked).map((e) => e.of)
  const targets = picked.filter(may)
  return { targets, leftOut: picked.length - targets.length }
}
