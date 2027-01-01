// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pure paging arithmetic shared by the pager and the paged lists.
export const PAGE_SIZES = [25, 50, 100] as const
export const DEFAULT_PAGE_SIZE = 50
/** The API never returns more than this per request (docs/api.md). */
export const API_MAX_LIMIT = 200

/** `?page=` -> a page number >= 1; anything else is page 1. */
export function parsePage(v: unknown): number {
  const raw = Array.isArray(v) ? v[0] : v
  const n = typeof raw === 'string' && /^\d{1,7}$/.test(raw) ? Number(raw) : 1
  return n >= 1 ? n : 1
}

export function parsePageSize(v: unknown): number {
  const n = Number(v)
  return (PAGE_SIZES as readonly number[]).includes(n) ? n : DEFAULT_PAGE_SIZE
}

export const pageCount = (total: number, size: number) => Math.max(1, Math.ceil(Math.max(0, total) / Math.max(1, size)))
export const offsetOf = (page: number, size: number) => (Math.max(1, page) - 1) * size
/** The last page that has rows (page 1 for an empty list). */
export const clampPage = (page: number, total: number, size: number) =>
  Math.min(Math.max(1, page), pageCount(total, size))

/** 1-based first and last row shown on a page ("1-50 of 1,234"); 0/0 for an empty list. */
export function rangeOf(page: number, size: number, total: number, shown = size): { from: number; to: number } {
  if (total <= 0 || shown <= 0) return { from: 0, to: 0 }
  const from = offsetOf(page, size) + 1
  return { from: Math.min(from, total), to: Math.min(total, from + shown - 1) }
}

/** The page to ask for after the list shrank under us (e.g. a ban lifted on the last page); null = keep. */
export function pageAfterLoad(page: number, total: number, size: number, shown: number): number | null {
  if (shown === 0 && total > 0 && page > 1) return clampPage(page, total, size)
  return null
}
