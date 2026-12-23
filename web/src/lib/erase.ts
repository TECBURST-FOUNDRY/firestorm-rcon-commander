// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pure rules of "Remove player data" (unit tested): which kind a typed value is, the selection of identities, when the
// button may be pressed and what an error of the removal means.
import type { EraseIdentity, EraseKind, ErasePreview } from '../api'
import { errorMessage, t } from '../i18n'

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

export type EraseFailure = 'changed' | 'online' | 'busy' | 'unknown' | 'other'
/**
 * A 503 `internal` with `Retry-After`: the events the servers reported are not all written yet, nothing was changed, and a
 * moment later it works. The database that does not answer is the same answer; it is also nothing changed and also "try again".
 */
export const isBusy = (e: unknown) => (e as { status?: number })?.status === 503 && (e as { code?: string })?.code === 'internal'
/** What the page does with a failed removal: look again (changed), say the person is online, say it is busy, say it is not known if it went through. */
export function failureOf(e: unknown): EraseFailure {
  const code = (e as { code?: string })?.code
  return code === 'changed' ? 'changed' : code === 'player_online' ? 'online' : isBusy(e) ? 'busy' : code === 'outcome_unknown' ? 'unknown' : 'other'
}
/** The sentence for an error of the two erase routes: the generic one, except for the busy answer. */
export const eraseErrorMessage = (e: unknown) => (isBusy(e) ? t('erase.busy') : errorMessage(e))

/** The kind in the vocabulary of `Sensitive`. */
export const sensitiveKind = (k: EraseKind) => (k === 'steamId' ? 'steam' : k)

export type EraseCountKey = 'sessions' | 'logLines' | 'checks' | 'audit' | 'bans'
/**
 * The count lines of the last steps that say something: a zero is left out ("0 bans stay", "0 chat message checks" tell
 * nobody anything), except the history entries, where 0 says that the person was never in the history.
 */
export const worthShowing = (counts: Readonly<Record<EraseCountKey, number>>, keys: readonly EraseCountKey[]) => keys.filter((k) => k === 'sessions' || counts[k] > 0)

/** Whose data it is: the names of the picked identities (or of the one history row) and the picked identifiers. */
export interface EraseWhose { names: string[]; idents: { kind: EraseKind; value: string }[] }
export function whoseOf(identities: readonly EraseIdentity[], selected: ReadonlySet<string>, fallbackName = ''): EraseWhose {
  const picked = identities.filter((i) => selected.has(identKey(i)))
  const names = [...new Set(picked.flatMap((i) => i.names))]
  return { names: names.length ? names : fallbackName ? [fallbackName] : [], idents: picked.map((i) => ({ kind: i.kind, value: i.value })) }
}
