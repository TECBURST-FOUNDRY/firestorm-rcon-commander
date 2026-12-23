// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pure rules of the chat moderation screens (unit tested): what may be shown before a decision, how the lists grow, the
// words for states and test results.
import type { ChatMessage, ChatModerationInput, ChatReviewItem, ChatReviewView, ChatServiceState, ChatTestResult, ChatVerdict, ChatScore } from '../api'

/** The four decisions, in the order of the buttons. */
export const VERDICTS: readonly ChatVerdict[] = ['abuse', 'spam', 'neither', 'unsure']

/** The name colour of the chat feed: team colours, everything else muted. */
export const teamClass = (team: string) => (team === 'GDI' ? 'text-gdi' : team === 'Nod' ? 'text-nod' : 'text-muted')

/**
 * Scores, reason, language and model may be shown only for an item a person decided. The server sends none of it before
 * (docs/api.md), and a view that shows it must ask here, so a stale or wrong answer cannot leak it either.
 */
export const revealed = (i: ChatReviewItem) => i.verdict !== null && i.result !== null

/** A decision is made, but the service has not answered yet (or never will): no scores to show. */
export const notScoredYet = (i: ChatReviewItem) => i.verdict !== null && i.result === null

/** The text of an item the page may put in a sentence for a screen reader: names and text only, never a score. */
export const messageLabel = (m: ChatMessage) => `${m.name}: ${m.text}`

/** Distance to the marked message as the locale writes it: "-42 s", "+2 min". 0 is the marked message itself. */
export function fmtDistance(seconds: number, locale: string): string {
  const abs = Math.abs(seconds)
  const [value, unit] = abs >= 120 ? [Math.round(seconds / 60), 'minute'] as const : [seconds, 'second'] as const
  return new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'narrow', signDisplay: 'exceptZero' }).format(value)
}

/** A score or a threshold as a whole percentage. */
export const pctNum = (n: number) => Math.round(n * 100)
export const pct = (s: ChatScore | null) => (s ? pctNum(s.score) : null)

/** Does this item belong in the list `view` as the server counts it? A decided item leaves "open" and "other". */
export const inView = (i: ChatReviewItem, view: ChatReviewView) => (view === 'done' ? i.verdict !== null : i.verdict === null)

/**
 * The offset of the next "load more". Decided items leave "open" and "other" on the server, so counting every item on the
 * screen would skip messages nobody has seen; only items that still belong to the view count there.
 */
export const loadMoreOffset = (items: readonly ChatReviewItem[], view: ChatReviewView) => items.filter((i) => inView(i, view)).length

/** Adds a page to the list without doubles (an item that moved shows up in two pages); the first copy stays where it is. */
export function mergePage(have: readonly ChatReviewItem[], page: readonly ChatReviewItem[]): ChatReviewItem[] {
  const seen = new Set(have.map((i) => i.id))
  return [...have, ...page.filter((i) => !seen.has(i.id))]
}

/** Puts a changed item in place; the list does not jump. An item that is not in the list is left out. */
export const replaceItem = (items: readonly ChatReviewItem[], next: ChatReviewItem) => items.map((i) => (i.id === next.id ? next : i))

/** The next message that still wants a decision after `id`, or the first one before it; null when none. */
export function nextOpenId(items: readonly ChatReviewItem[], id: string): string | null {
  const at = items.findIndex((i) => i.id === id)
  const open = (i: ChatReviewItem) => i.verdict === null
  return (items.slice(at + 1).find(open) ?? items.slice(0, Math.max(0, at)).find(open))?.id ?? null
}

/** Locale key of the line that says what an undecided item's state means to the person looking at it. */
export const waitingKey = (i: ChatReviewItem) => (i.state === 'failed' ? 'moderation.stateFailed' : i.state === 'scored' ? '' : 'moderation.stateNotScored')

/** Locale key of what a decision's delivery to the service means (queued, gone), or ''. */
export const deliveryKey = (i: ChatReviewItem) => (i.verdictState === 'queued' ? 'moderation.deliveryQueued' : i.verdictState === 'gone' ? 'moderation.deliveryGone' : '')

/** The service state as a tone for its badge. */
export function stateTone(s: ChatServiceState): 'ok' | 'warn' | 'danger' | 'muted' {
  if (s === 'ok') return 'ok'
  if (s === 'off') return 'muted'
  if (s === 'not_ready' || s === 'connecting' || s === 'unavailable') return 'warn'
  return 'danger'
}

/** Locale key of what the test button found. */
export function testKey(r: ChatTestResult): string {
  if (r.error) return `chatmod.test_${r.error}`
  return r.ok ? (r.contextReady ? 'chatmod.test_ok' : 'chatmod.test_context_not_ready') : 'chatmod.test_failed'
}
/** Does the test result count as working (a green line)? */
export const testWorks = (r: ChatTestResult) => r.ok && r.error !== 'other_client'

/** What the settings form may send: the key only when one was typed (an empty field keeps the stored key; "" would delete it); `newService` only after the person said the address is another service. */
export function settingsBody(f: { enabled: boolean; url: string; key: string }, newService = false): ChatModerationInput {
  const body: ChatModerationInput = { enabled: f.enabled, url: f.url.trim() }
  if (f.key !== '') body.key = f.key
  if (newService) body.newService = true
  return body
}
/** The body of the test: nothing typed means the stored settings are tested. */
export function testBody(f: { url: string; key: string }, stored: { url: string }): { url?: string; key?: string } {
  const body: { url?: string; key?: string } = {}
  if (f.url.trim() !== stored.url) body.url = f.url.trim()
  if (f.key !== '') body.key = f.key
  return body
}

/** The origin (scheme, host, port) of an address; '' when it is not one. The key is needed again when this changes. */
export function originOf(url: string): string {
  try { const u = new URL(url.trim()); return u.protocol === 'http:' || u.protocol === 'https:' ? u.origin : '' } catch { return '' }
}
/** A new key must come with the address when its origin is another one than the stored one (or none was stored). */
export const needsKey = (url: string, stored: { url: string }) => !!url.trim() && originOf(url) !== originOf(stored.url)

/** The same words for "at most" polling: only while the page is visible. */
export const POLL_MS = 60_000

/** A language code as the reader's language writes it ("de" -> "German"); the code itself when the browser does not know it. */
export function languageName(code: string, locale: string): string {
  try { return new Intl.DisplayNames([locale], { type: 'language' }).of(code) ?? code } catch { return code }
}
