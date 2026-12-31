// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

/** The days in the field, 0 to 3650, or null. The field gives a text at first and a number once somebody typed in it. */
export function readRetention(field: string | number): number | null {
  const v = String(field).trim()
  return /^\d{1,4}$/.test(v) && +v <= 3650 ? +v : null
}
