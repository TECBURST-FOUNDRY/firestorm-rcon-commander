// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Names, addresses and numbers inside a sentence that runs from right to left. Without help the browser guesses from
// the neighbours: "Raveshaw (3)" becomes "(Raveshaw (3" and "45 ms" becomes "ms 45". In a template that is <bdi> or dir;
// these characters are for text alone: messages with parameters, toasts, titles, aria-label.
// They belong to what is shown, never to a value: see plainText().
/** Start of a piece whose own first letter gives its direction. */
export const FSI = '\u2068'
/** Start of a piece that runs from left to right. */
export const LRI = '\u2066'
export const PDI = '\u2069'

/** Wraps every {parameter} of the messages of a right-to-left language, so that no caller has to think of it. A message
 * that isolates by itself ("\u2066{from}-{to}\u2069": the range as a whole) stays as it is. */
export function isolateParams<T>(messages: T): T {
  if (typeof messages === 'string') return isolateMessage(messages) as T
  if (!messages || typeof messages !== 'object') return messages
  return Object.fromEntries(Object.entries(messages).map(([k, v]) => [k, isolateParams(v)])) as T
}
function isolateMessage(s: string): string {
  let depth = 0
  return s.replace(/[\u2066-\u2069]|\{\w+\}/g, (m) => {
    if (m === PDI) {
      depth--
      return m
    }
    if (m.length === 1) {
      depth++
      return m
    }
    return depth > 0 ? m : `${FSI}${m}${PDI}`
  })
}

/** Without any character that turns text: for a translated text that becomes a value (typed into a field, sent, copied).
 * What a search compares is searchText(). */
export const plainText = (s: string) => s.replace(/[\u202a-\u202e\u2066-\u2069]/g, '')

/** A name, a reason, a line of the game as it is shown. Whoever chose it may have put characters into it that turn the text
 * behind it: a PDI ends even the isolate of a <bdi>, and an override (RLO) then writes the rest of the line backwards. So
 * overrides, embeddings and every isolate without its partner go; closed isolates stay, which is what our own messages have,
 * so that this may be used on a finished text too. The marks LRM, RLM and ALM stay: Arabic and Hebrew need them, and they
 * turn nothing. Only for showing: what is sent, copied or compared stays as it is. */
export function bidiSafe<T extends string | number | null | undefined>(s: T): T
export function bidiSafe(s: string | number | null | undefined) {
  if (typeof s !== 'string' || !/[\u202a-\u202e\u2066-\u2069]/.test(s)) return s
  const out: string[] = []
  let open: number[] = []
  const drop = () => {
    for (const i of open) out[i] = ''
    open = []
  }
  for (const c of s) {
    if (c >= '\u202a' && c <= '\u202e') continue
    if (c === '\n' || c === '\r' || c === '\u2029') drop() // the end of a paragraph ends its isolates
    if (c === PDI) {
      if (open.pop() === undefined) continue
    } else if (c >= '\u2066' && c <= '\u2068') open.push(out.length)
    out.push(c)
  }
  drop()
  return out.join('')
}
/** Every character that takes no room on the screen, but not the line breaks. */
const UNSEEN = /(?![\t\n\r])[\p{Cf}\p{DI}\p{Cc}]/gu
/** The text without them: what somebody reads, when it matters that nothing hides between two letters (lib/masker.ts). Seen()
 * in internal/textsafe is the same rule for the server; both are checked against internal/textsafe/testdata/seen.json. */
export const seenText = (s: string) => s.replace(UNSEEN, '')
/** What a search compares, so that a player is found by what the screen shows: `searchText(name).includes(searchText(typed))`. */
export const searchText = (s: string) => seenText(s).toLowerCase().trim()
/** A name as it is shown; `none` for one that shows nothing (U+2800 is an empty braille cell). */
export const nameShown = (name: string | undefined, none: string) =>
  name && /[^\s\u2800]/.test(seenText(name)) ? bidiSafe(name) : none
/** A player on the server: without a visible name her number, so that a question names somebody. */
export const playerShown = (p: { id: string | number; name: string }) => nameShown(p.name, `#${p.id}`)
/** The parameters of a message, safe to stand in it. */
export const safeParams = <T>(p: T): T =>
  (!p || typeof p !== 'object'
    ? p
    : Array.isArray(p)
      ? p.map((v) => (typeof v === 'string' ? bidiSafe(v) : v))
      : Object.fromEntries(Object.entries(p).map(([k, v]) => [k, typeof v === 'string' ? bidiSafe(v) : v]))) as T
