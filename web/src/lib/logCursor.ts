// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

/**
 * Where a client stands in one server's log. The line numbers (`seq`) belong to one run of the server's instance (its
 * `epoch`, docs/api.md): a replaced instance or a restarted panel numbers from 1 again, and lines below the last
 * number seen would be dropped as repeats. A new epoch starts the log over.
 */
export class LogCursor {
  last = 0
  epoch = ''
  /** true when the line is new (and moves the cursor), false for one seen already */
  accept(seq: number): boolean {
    if (seq <= this.last) return false
    this.last = seq
    return true
  }
  /** The server named the run its numbers belong to. True when that is another one than before: the caller clears its lines. */
  setEpoch(epoch: string): boolean {
    const changed = this.epoch !== '' && this.epoch !== epoch
    this.epoch = epoch
    if (changed) this.last = 0
    return changed
  }
  /** another server: nothing of the old one counts */
  reset() {
    this.last = 0
    this.epoch = ''
  }
  /** the resume part of the stream's address */
  query(): string {
    return this.last ? `&since=${this.last}${this.epoch ? `&epoch=${encodeURIComponent(this.epoch)}` : ''}` : ''
  }
}
