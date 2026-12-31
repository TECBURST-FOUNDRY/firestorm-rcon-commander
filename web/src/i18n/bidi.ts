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
    if (m === PDI) { depth--; return m }
    if (m.length === 1) { depth++; return m }
    return depth > 0 ? m : `${FSI}${m}${PDI}`
  })
}

/** Without isolates: for a translated text that becomes a value (typed into a field, sent, copied). */
export const plainText = (s: string) => s.replace(/[\u2066-\u2069]/g, '')
