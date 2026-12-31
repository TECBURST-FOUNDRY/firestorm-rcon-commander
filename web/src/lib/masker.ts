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
const IPV6_CANDIDATE = /(?<![0-9a-zA-Z:.])[0-9a-fA-F:.]*:[0-9a-fA-F:.]*(?![0-9a-zA-Z:])/g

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

/** Replace every sensitive token in free text. Pure and idempotent. */
export function maskText(text: string, mask: string = MASK): string {
  if (!text) return text
  let out = text.replace(KEYED, (m, key: string, val: string) =>
    NO_MASK_TOKENS.has(val.toLowerCase()) ? m : key + mask,
  )
  out = out.replace(DASHED_ID, mask)
  out = out.replace(STEAM_HEX, mask).replace(STEAM_DEC, mask)
  out = out.replace(IPV6_CANDIDATE, (m) => {
    const trimmed = m.replace(/[.:]+$/, (t) => (t.startsWith('::') ? '' : t)) // keep "::" ending
    return isIPv6(trimmed) || isIPv6(m) ? (isIPv6(m) ? mask : mask + m.slice(trimmed.length)) : m
  })
  out = out.replace(IPV4, mask)
  out = out.replace(UUID_GAME, mask).replace(HWID, mask)
  return out
}

/**
 * maskText for a text as the screen shows it: a character nobody sees must not split an address so that it stays readable.
 * So the text without such characters is masked too. Where both find the same, the first is shown: it keeps the isolates of
 * our own messages.
 */
export function maskShown(text: string): string {
  const safe = bidiSafe(text), masked = maskText(safe)
  const seen = seenText(safe)
  if (seen === safe) return masked
  const full = maskText(seen)
  if (full === seen || full === seenText(masked)) return masked
  // a piece that only the first one hid ("abc" and an address behind an unseen character) would come back: hide it all
  const first = new Set(seenText(masked).split(/\s+/)), second = new Set(full.split(/\s+/))
  return seen.split(/\s+/).some((x) => second.has(x) && !first.has(x)) ? MASK : full
}

export function containsSensitive(text: string): boolean {
  return maskText(text, '\u0000') !== text
}
