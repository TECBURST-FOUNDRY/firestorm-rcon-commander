// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

/** Seconds to wait before try number `attempt` (0, 1, 2 ...): 3, 6, 12, 24, then every 30. */
export function retryDelay(attempt: number): number {
  return Math.min(30, 3 * 2 ** Math.max(0, attempt))
}
