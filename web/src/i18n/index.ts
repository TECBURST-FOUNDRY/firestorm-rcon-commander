// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { createI18n } from 'vue-i18n'
import en from '../locales/en.json'
import { bidiSafe, FSI, isolateParams, PDI, safeParams } from './bidi'
import languages from './languages.json'
import { pluralRules } from './plural'

export type Locale = keyof typeof languages
export const LOCALES = Object.keys(languages) as Locale[]
export const LOCALE_NAMES = Object.fromEntries(LOCALES.map((l) => [l, languages[l].name])) as Record<Locale, string>
/** Flag file name (flag-icons) per language; the flags are decorative. */
export const LOCALE_FLAGS = Object.fromEntries(LOCALES.map((l) => [l, languages[l].flag])) as Record<Locale, string>
type Meta = { name: string; flag: string; forms: number; dir?: string; intl?: string; comma?: string }
const meta = (l: Locale): Meta => languages[l]
/** The writing direction is a property of the language; languages.json names only the ones that run from right to left. */
export const localeDir = (l: Locale): 'ltr' | 'rtl' => (meta(l).dir === 'rtl' ? 'rtl' : 'ltr')
/** The tag for Intl: for some languages it also says which digits are used (the game writes 0-9 everywhere). */
export const intlTag = (l: string): string => (isLocale(l) ? (meta(l).intl ?? l) : l)
const KEY = 'panel.locale'

export function isLocale(s: unknown): s is Locale {
  return typeof s === 'string' && (LOCALES as readonly string[]).includes(s)
}

/** Match one browser language tag (case-insensitive) to a supported locale, or null. */
export function matchTag(tag: string): Locale | null {
  const t = tag.toLowerCase()
  const exact = LOCALES.find((l) => l.toLowerCase() === t)
  if (exact) return exact
  const [base, ...rest] = t.split('-')
  if (base === 'zh') {
    // Simplified only: Traditional readers (zh-TW, zh-HK, zh-Hant) fall through to their next language
    return rest.includes('hant') || rest.some((p) => p === 'tw' || p === 'hk' || p === 'mo') ? null : 'zh-CN'
  }
  return LOCALES.find((l) => l.toLowerCase() === base) ?? (base === 'pt' ? 'pt-BR' : null)
}

/** Stored choice first, then the browser's language list in order, then English. */
export function detectLocale(stored: string | null, languages: readonly string[]): Locale {
  if (isLocale(stored)) return stored
  for (const l of languages) {
    const m = matchTag(l)
    if (m) return m
  }
  return 'en'
}

export function initialLocale(): Locale {
  let stored: string | null = null
  try {
    stored = localStorage.getItem(KEY)
  } catch {
    /* private mode */
  }
  return detectLocale(stored, typeof navigator !== 'undefined' ? (navigator.languages ?? [navigator.language]) : [])
}

export const i18n = createI18n({
  legacy: false,
  locale: 'en',
  fallbackLocale: 'en',
  messages: { en } as Record<string, typeof en>,
  pluralRules,
  missingWarn: false,
  fallbackWarn: false,
})
// Every name in a message comes in as a parameter, so this is the one place for all of them. useI18n() gives out this same object.
const translate = i18n.global.t as (...args: unknown[]) => string
i18n.global.t = ((...args: unknown[]) => translate(...args.map(safeParams))) as typeof i18n.global.t

// Every locale except English (bundled as the fallback) is its own chunk, fetched on first use.
const loaders = import.meta.glob(['../locales/*.json', '!../locales/en.json'], { import: 'default' }) as Record<
  string,
  () => Promise<Record<string, unknown>>
>
const loading = new Map<Locale, Promise<void>>()

/** Fetch the messages of a locale once; later calls return the same promise. A failed fetch can be retried. */
export function loadLocale(
  l: Locale,
  load: (l: Locale) => Promise<Record<string, unknown>> = (x) => loaders[`../locales/${x}.json`]!(),
): Promise<void> {
  if (l === 'en' || i18n.global.availableLocales.includes(l)) return Promise.resolve()
  let p = loading.get(l)
  if (!p) {
    p = load(l)
      .then((m) => {
        i18n.global.setLocaleMessage(l, (localeDir(l) === 'rtl' ? isolateParams(m) : m) as never)
      })
      .finally(() => loading.delete(l))
    loading.set(l, p)
  }
  return p
}

let latest = 0
/** Load, then switch: the UI never shows keys. Returns false when a newer switch superseded this one. */
export async function setLocale(
  l: Locale,
  opts: { load?: Parameters<typeof loadLocale>[1]; remember?: boolean } = {},
): Promise<boolean> {
  const mine = ++latest
  await loadLocale(l, opts.load)
  if (mine !== latest) return false
  i18n.global.locale.value = l
  if (typeof document !== 'undefined') {
    document.documentElement.lang = l
    document.documentElement.dir = localeDir(l)
  }
  if (opts.remember ?? true) {
    try {
      localStorage.setItem(KEY, l)
    } catch {
      /* ignore */
    }
  }
  return true
}

export const currentLocale = () => i18n.global.locale.value as Locale
/** A name or value for a text that is put together in a script (a title, "a · b"): safe to show, and kept apart in a right-to-left language. */
export const iso = (s: string) =>
  s && localeDir(currentLocale()) === 'rtl' ? `${FSI}${bidiSafe(s)}${PDI}` : bidiSafe(s)
/** Several names or values as one text for reading. */
export const isoList = (parts: readonly string[], separator = meta(currentLocale()).comma ?? ', ') =>
  parts.map(iso).join(separator)
export const t = (key: string, named?: Record<string, unknown>) =>
  named ? i18n.global.t(key, named) : i18n.global.t(key)

/** errorMessage for a refused grant: a person who signed in through a provider may hold their access through a
 * group or Discord role, which never authorises a direct grant (docs/api.md), so the refusal says why. */
export function grantErrorMessage(e: unknown, viaProvider: boolean): string {
  const base = errorMessage(e)
  const params = (e as { params?: Record<string, string> })?.params ?? {}
  if (viaProvider && (e as { code?: string })?.code === 'forbidden' && params.reason === 'grant')
    return `${base} ${i18n.global.t('errors.forbidden_grant_group')}`
  return base
}

/** Translate an API error. Unknown codes fall back to a generic message. */
export function errorMessage(e: unknown): string {
  const code = (e as { code?: string })?.code
  const params = (e as { params?: Record<string, string> })?.params ?? {}
  if (code === 'forbidden' && params.reason === 'reach') return i18n.global.t('errors.forbidden_reach')
  if (code === 'forbidden' && params.reason === 'grant') return i18n.global.t('errors.forbidden_grant')
  if (code === 'forbidden' && params.reason === 'self') return i18n.global.t('errors.forbidden_self')
  if (code === 'forbidden' && params.reason === 'waiting_binding')
    return i18n.global.t('errors.forbidden_waiting_binding', { binding: params.binding ?? '' })
  if (code === 'forbidden' && params.reason === 'waiting_tags')
    return i18n.global.t('errors.forbidden_waiting_tags', { binding: params.binding ?? '' })
  if (code === 'conflict' && params.reason === 'credentials_changed')
    return i18n.global.t('errors.conflict_credentials_changed')
  if (code === 'forbidden' && params.reason === 'host') return i18n.global.t('errors.forbidden_host')
  if (code === 'bad_request' && params.field === 'permissions') return i18n.global.t('errors.field_permissions')
  if (code === 'bad_request' && params.field && i18n.global.te(`errors.field_${params.field}`))
    return i18n.global.t(`errors.field_${params.field}`)
  if (code === 'second_factor_locked') {
    const hours = Math.max(1, Math.ceil(Number(params.retryAfter || 86400) / 3600))
    const wait = new Intl.NumberFormat(intlTag(currentLocale()), {
      style: 'unit',
      unit: 'hour',
      unitDisplay: 'long',
    }).format(hours)
    return i18n.global.t('errors.second_factor_locked', { wait })
  }
  if (code === 'managed_by_config')
    return i18n.global.t(
      i18n.global.te(`errors.managed_by_config_${params.object}`)
        ? `errors.managed_by_config_${params.object}`
        : 'errors.managed_by_config',
    )
  if (code && i18n.global.te(`errors.${code}`)) return i18n.global.t(`errors.${code}`, params)
  return i18n.global.t('errors.unknown')
}
