// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pure rules of "Remove player data" (unit tested): which kind a typed value is, the selection of identities, when the
// button may be pressed and what an error of the removal means.
import type { EraseIdentity, EraseKind, ErasePreview } from '../api'

export const ERASE_KINDS: readonly EraseKind[] = ['steamId', 'uuid', 'hwid']

/** The kind a typed value most likely is; null when it could be anything (then the person chooses). */
export function detectKind(raw: string): EraseKind | null {
  const v = raw.trim()
  if (/^(7656119\d{10}|0x0?1100001[0-9a-f]{8}|STEAM_[0-5]:[01]:\d+|\[U:1:\d+\])$/i.test(v)) return 'steamId'
  if (/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(v)) return 'uuid'
  if (/^m[0-9a-f]{16}$/i.test(v)) return 'hwid'
  return null
}

/** The key of an identity in a selection (the API names it by kind and value). */
export const identKey = (i: { kind: EraseKind; value: string }) => `${i.kind}\u0000${i.value}`

/** The picks the API wants for a selection. */
export const picksOf = (identities: readonly EraseIdentity[], selected: ReadonlySet<string>) =>
  identities.filter((i) => selected.has(identKey(i))).map((i) => ({ kind: i.kind, value: i.value }))

/** The selection after a new preview: what the person picked and that still exists; the server's own preselection when nothing is left. */
export function selectionAfter(previous: ReadonlySet<string> | null, p: ErasePreview): Set<string> {
  const here = new Set(p.identities.map(identKey))
  const kept = previous ? [...previous].filter((k) => here.has(k)) : []
  return new Set(kept.length ? kept : p.identities.filter((i) => i.selected).map(identKey))
}

/**
 * May "Continue" be pressed? Only with something picked, and only when the counts and the token on the screen are those
 * of exactly this selection (not while a newer count is on its way, not after a failed one).
 */
export function canContinue(s: { picked: number; counting: boolean; countedFor: string; selection: string; hasToken: boolean }) {
  return s.picked > 0 && !s.counting && s.hasToken && s.countedFor === s.selection
}

/** A history row that holds no identifier at all is removed alone: nothing to pick, an empty `picks`. */
export const removesAlone = (p: ErasePreview) => p.identities.length === 0

export type EraseFailure = 'changed' | 'online' | 'unknown' | 'other'
/** What the page does with a failed removal: look again (changed), say the person is online, say it is not known if it went through. */
export function failureOf(e: unknown): EraseFailure {
  const code = (e as { code?: string })?.code
  return code === 'changed' ? 'changed' : code === 'player_online' ? 'online' : code === 'outcome_unknown' ? 'unknown' : 'other'
}

/** The kind in the vocabulary of `Sensitive`. */
export const sensitiveKind = (k: EraseKind) => (k === 'steamId' ? 'steam' : k)
