// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { reactive } from 'vue'
import { currentLocale, intlTag } from '../i18n'

export function fmtNumber(n: number): string {
  return new Intl.NumberFormat(intlTag(currentLocale())).format(n)
}
// ---- Display preferences for times (the only place that formats dates and times) ----
export type TimeFormat = 'auto' | '24' | '12'
/** 'local' = browser time zone, 'UTC', or an IANA name such as 'Europe/Berlin'. */
export type TimeZonePref = string
export interface TimeOptions {
  format: TimeFormat
  zone: TimeZonePref
  locale?: string
}

const K_FORMAT = 'panel.timeFormat'
const K_ZONE = 'panel.timeZone'
/** What this browser remembers; without storage (private mode) nothing. */
export const store = {
  get(k: string): string | null {
    try {
      return localStorage.getItem(k)
    } catch {
      return null
    }
  },
  set(k: string, v: string) {
    try {
      localStorage.setItem(k, v)
    } catch {
      /* private mode */
    }
  },
}

export function isTimeFormat(s: unknown): s is TimeFormat {
  return s === 'auto' || s === '24' || s === '12'
}
export function isValidZone(z: string): boolean {
  if (z === 'local' || z === 'UTC') return true
  try {
    new Intl.DateTimeFormat('en', { timeZone: z })
    return true
  } catch {
    return false
  }
}

const storedFormat = store.get(K_FORMAT)
const storedZone = store.get(K_ZONE)
/** Reactive, so templates calling fmt* re-render when the preference changes. */
export const timePrefs = reactive({
  format: (isTimeFormat(storedFormat) ? storedFormat : '24') as TimeFormat,
  zone: (storedZone && isValidZone(storedZone) ? storedZone : 'local') as TimeZonePref,
})
export function setTimeFormat(f: TimeFormat) {
  timePrefs.format = f
  store.set(K_FORMAT, f)
}
export function setTimeZone(z: TimeZonePref) {
  if (!isValidZone(z)) return
  timePrefs.zone = z
  store.set(K_ZONE, z)
}

/** The browser's own IANA zone name. */
export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}
/** All IANA zones the browser knows, for the picker. */
export function listTimeZones(): string[] {
  const f = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf
  const zones = f ? f('timeZone') : []
  return zones.includes('UTC') ? zones : ['UTC', ...zones]
}
/** Short label of the active zone when it is not the browser's ('UTC', 'Europe/Berlin'); '' for local. */
export function zoneHint(zone: TimeZonePref = timePrefs.zone): string {
  return zone === 'local' ? '' : zone
}

const cache = new Map<string, Intl.DateTimeFormat>()
function dtf(kind: 'time' | 'datetime', o: TimeOptions): Intl.DateTimeFormat {
  const zone = o.zone === 'local' || !isValidZone(o.zone) ? undefined : o.zone
  const locale = intlTag(o.locale ?? currentLocale())
  const key = `${kind}|${locale}|${o.format}|${zone ?? ''}`
  let f = cache.get(key)
  if (!f) {
    const opts: Intl.DateTimeFormatOptions =
      kind === 'time' ? { timeStyle: 'medium' } : { dateStyle: 'medium', timeStyle: 'short' }
    if (o.format !== 'auto') opts.hourCycle = o.format === '24' ? 'h23' : 'h12'
    if (zone) opts.timeZone = zone
    f = new Intl.DateTimeFormat(locale, opts)
    cache.set(key, f)
  }
  return f
}
export function formatTime(iso: string, o: TimeOptions): string {
  return dtf('time', o).format(new Date(iso))
}
export function formatDateTime(iso: string | null, o: TimeOptions): string {
  return iso ? dtf('datetime', o).format(new Date(iso)) : ''
}

export function fmtDateTime(iso: string | null): string {
  return formatDateTime(iso, { format: timePrefs.format, zone: timePrefs.zone })
}
/** The day alone, for a narrow row: what stands before the comma of the full date (Arabic has a comma of its own). */
export const fmtDay = (iso: string | null): string => fmtDateTime(iso).split(/[,،]/)[0]!
export function fmtTime(iso: string): string {
  return formatTime(iso, { format: timePrefs.format, zone: timePrefs.zone })
}
const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ['year', 31536000],
  ['month', 2592000],
  ['day', 86400],
  ['hour', 3600],
  ['minute', 60],
  ['second', 1],
]
export function fmtRelative(iso: string | null, now = Date.now()): string {
  if (!iso) return ''
  const diff = Math.round((new Date(iso).getTime() - now) / 1000)
  const rtf = new Intl.RelativeTimeFormat(intlTag(currentLocale()), { numeric: 'auto' })
  for (const [unit, secs] of UNITS) {
    if (Math.abs(diff) >= secs || unit === 'second') return rtf.format(Math.round(diff / secs), unit)
  }
  return ''
}
/** "1:05 h" / "42 min", the unit spelled by Intl for the active language. */
export function fmtDuration(fromIso: string, toIso: string | null, locale: string = currentLocale()): string {
  const ms = (toIso ? new Date(toIso).getTime() : Date.now()) - new Date(fromIso).getTime()
  const m = Math.max(0, Math.round(ms / 60000))
  const h = Math.floor(m / 60)
  const unit = (n: number, u: 'hour' | 'minute') =>
    new Intl.NumberFormat(intlTag(locale), {
      style: 'unit',
      unit: u,
      unitDisplay: u === 'hour' ? 'narrow' : 'short',
    }).formatToParts(n)
  if (!h)
    return unit(m, 'minute')
      .map((p) => p.value)
      .join('')
  const label = unit(h, 'hour')
    .filter((p) => p.type === 'unit')
    .map((p) => p.value)
    .join('')
    .trim()
  return `${h}:${String(m % 60).padStart(2, '0')} ${label}`
}
