// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import type { ConfigProblem } from '../api'

/** The largest file the server reads (internal/config MaxSize). */
export const CONFIG_MAX_BYTES = 256 * 1024

/**
 * The offset in `text` of a 1-based line and column (the server counts columns in characters). Lines end at
 * "\n", "\r\n" or a lone "\r". A line or column past the end gives the end of that line, or of the text.
 */
export function offsetOf(text: string, line: number, column: number): number {
  if (!(line > 1)) return Math.max(0, Math.min(Math.max(1, column) - 1, lineEnd(text, 0)))
  let pos = 0
  for (let l = 1; l < line; l++) {
    const next = nextLine(text, pos)
    if (next < 0) return text.length
    pos = next
  }
  return pos + Math.min(Math.max(1, column) - 1, lineEnd(text, pos) - pos)
}

function lineEnd(text: string, from: number): number {
  const m = /\r\n|\n|\r/.exec(text.slice(from))
  return m ? from + m.index : text.length
}
function nextLine(text: string, from: number): number {
  const m = /\r\n|\n|\r/.exec(text.slice(from))
  return m ? from + m.index + m[0].length : -1
}

/** `line:column` of a problem, or "" for a problem that names no place (line 0). */
export const placeOf = (p: Pick<ConfigProblem, 'line' | 'column'>): string => (p.line > 0 ? `${p.line}:${Math.max(1, p.column)}` : '')

/** The size of a text as the server counts it (UTF-8 bytes). */
export const byteLength = (s: string): number => new TextEncoder().encode(s).length
