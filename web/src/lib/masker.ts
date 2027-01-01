// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { bidiSafe, seenText } from '../i18n/bidi'

// Masks identifiers that must not appear on a stream: IPv4, IPv6, UUIDs,
// SteamIDs, HWIDs. Formats come from docs/design.md and real game log lines:
//   PLAYER | Enter; | GDI,256,Name | from | 192.168.1.1 | hwid | mEFD82363000001A4 | ...
//   PLAYER | HWID; | player | GDI,256,Name | hwid | mEFD82363000001A4 | UUID | a076c4156-3071

export const MASK = '••••••'

// a dashed id: standard UUIDs, and the game's HWIDs and UUIDs, whose groups are longer (9-4-4-4-12, 9-4-5-4-11).
// The same pattern as idRe in internal/privacy/privacy.go.
const DASHED_ID = /\b[0-9a-f]{6,}(?:-[0-9a-f]{3,}){2,}\b/gi
// a cut-off one: long hex, dash, digits (a076c4156-3071)
const UUID_GAME = /\b(?=[0-9a-f]*\d)[0-9a-f]{7,}-\d{3,}\b/gi
const STEAM_HEX = /\b0x0110[0-9a-f]{12}\b/gi
const STEAM_DEC = /\b7656119\d{10}\b/g
// "hwid | X", "UUID | X", "steam | X": whatever follows the key is the value
const KEYED = /(\b(?:hwid|uuid|steamid|steam)\b\s*(?:\||:|=)\s*)(?!\s|\|)([^\s|,;]+)/gi
// m + 16 hex (real HWID), or any long hex run with a digit in it
const HWID = /\b(?=[mM]?[0-9a-f]*\d)[mM]?[0-9a-f]{16,}\b/gi
const IPV4 = /(?<![\w.])(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?![\w]|\.\d)/g
// one run of its characters, not `x*:x*`: that takes minutes for a very long run
const IPV6_CANDIDATE = /(?<![0-9a-zA-Z:.])[0-9a-fA-F:.]+(?![0-9a-zA-Z:])/g

const NO_MASK_TOKENS = new Set(['nosteam', 'none', 'unknown'])

export function isIPv6(s: string): boolean {
  if (!/^[0-9a-fA-F:.]+$/.test(s) || !s.includes(':')) return false
  let body = s
  let v4Groups = 0
  const lastColon = s.lastIndexOf(':')
  const tail = s.slice(lastColon + 1)
  if (tail.includes('.')) {
    if (!/^(?:\d{1,3}\.){3}\d{1,3}$/.test(tail)) return false
    body = s.slice(0, lastColon + 1) + '0:0'
    v4Groups = 0
  }
  const dbl = body.split('::')
  if (dbl.length > 2) return false
  const groups = (part: string) => (part === '' ? [] : part.split(':'))
  const ok = (g: string[]) => g.every((x) => /^[0-9a-fA-F]{1,4}$/.test(x))
  if (dbl.length === 2) {
    const a = groups(dbl[0]!)
    const b = groups(dbl[1]!)
    return ok(a) && ok(b) && a.length + b.length + v4Groups <= 7
  }
  const g = groups(body)
  return ok(g) && g.length === 8 // without "::" it must be the full form; "12:30:45" is a time
}

function hideIn(text: string, hide: (piece: string) => string): string {
  if (!text) return text
  let out = text.replace(KEYED, (m, key: string, val: string) =>
    NO_MASK_TOKENS.has(val.toLowerCase()) ? m : key + hide(val),
  )
  out = out.replace(DASHED_ID, hide)
  out = out.replace(STEAM_HEX, hide).replace(STEAM_DEC, hide)
  out = out.replace(IPV6_CANDIDATE, (m) => {
    if (!m.includes(':')) return m
    let end = m.length
    while (end && (m[end - 1] === '.' || m[end - 1] === ':')) end--
    // the end of a sentence is not part of it, a "::" at the end may be
    const it = [
      m,
      ...(end && m.startsWith('::', end) && m[end + 2] !== ':' ? [m.slice(0, end + 2)] : []),
      m.slice(0, end),
    ].find(isIPv6)
    return it ? hide(it) + m.slice(it.length) : m
  })
  out = out.replace(IPV4, (m) => hide(m))
  out = out.replace(UUID_GAME, hide).replace(HWID, hide)
  return out
}

/** Stands for a hidden character while the patterns run one after the other, so that the length stays. */
const HIDDEN = '\ue000'
/** Which characters are hidden. */
function hiddenIn(text: string): boolean[] {
  const one = hideIn(text, (piece) => HIDDEN.repeat(piece.length))
  const hidden = Array.from({ length: text.length }, (_, i) => one[i] === HIDDEN && text[i] !== HIDDEN)
  // an earlier pattern may have taken a part of these ("a076c4156-3071::1"), which then are not found any more
  for (const re of [UUID_GAME, HWID])
    for (const m of text.matchAll(re)) hidden.fill(true, m.index, m.index + m[0].length)
  return hidden
}

/** Replace every sensitive token in free text. */
export function maskText(text: string, mask: string = MASK): string {
  if (!text) return text
  const hidden = hiddenIn(text)
  let out = '',
    from = 0
  for (let i = 0; i < text.length; i++) {
    if (!hidden[i]) continue
    out += text.slice(from, i) + mask
    while (hidden[i]) i++
    from = i
  }
  return from ? out + text.slice(from) : text
}

/**
 * maskText for a text as the screen shows it. A character nobody sees must neither split an address so that it stays
 * readable, nor glue it to its neighbour so that it is not found: so the text is looked at with and without such characters,
 * and what either way finds is hidden. Then again, until nothing is left: a hidden address may have been the neighbour that
 * kept the next one from being found.
 */
export function maskShown(text: string): string {
  let out = text
  for (let i = 0; i < 20; i++) {
    const next = maskOnce(out)
    if (next === out) return out
    out = next
  }
  return MASK // a text made for it
}
function maskOnce(text: string): string {
  const safe = bidiSafe(text),
    seen = seenText(safe)
  if (seen === safe) return maskText(safe)
  const a = hiddenIn(safe),
    b = hiddenIn(seen)
  let out = '',
    unseen = '',
    at = 0,
    hidden = false
  for (let i = 0; i < safe.length; i++) {
    // the same characters in the same order, so what `seen` does not have here is an unseen one
    if (safe[i] !== seen[at] || !seenText(safe.slice(i, i + (safe.codePointAt(i)! > 0xffff ? 2 : 1)))) {
      unseen += safe[i]
      continue
    }
    const hide = a[i] || b[at]
    if (!hide) out += unseen + safe[i]
    else if (!hidden) out += unseen + MASK
    unseen = ''
    hidden = hide
    at++
  }
  return bidiSafe(out + unseen) // an isolate may have lost its partner inside an address
}

export function containsSensitive(text: string): boolean {
  return hiddenIn(text).includes(true)
}
