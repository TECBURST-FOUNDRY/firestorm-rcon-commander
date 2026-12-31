// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { copyText } from '../lib/copyText'
import { maskText } from '../lib/masker'
import { fmtDateTime, fmtDay, fmtDuration, fmtNumber } from '../lib/format'
import { announceLine, gameReason } from '../lib/announce'
import { FSI, isolateParams, LRI, PDI, plainText } from './bidi'
import languages from './languages.json'
import { errorMessage, i18n, intlTag, iso, isoList, loadLocale, localeDir, LOCALES, setLocale, t } from './index'

const ISOLATE = /[\u2066-\u2069]/

describe('direction', () => {
  it('is a property of the language: only Arabic runs from right to left', () => {
    expect(LOCALES.filter((l) => localeDir(l) === 'rtl')).toEqual(['ar'])
    for (const m of Object.values(languages)) expect(['ltr', 'rtl', undefined]).toContain((m as { dir?: string }).dir)
  })
  it('goes to the document with the language, and only when its messages are in', async () => {
    const documentElement = { lang: 'en', dir: '' }
    vi.stubGlobal('document', { documentElement })
    try {
      await expect(setLocale('ar', { load: () => Promise.reject(new Error('net')), remember: false })).rejects.toThrow()
      expect(documentElement).toEqual({ lang: 'en', dir: '' })
      await setLocale('ar', { remember: false })
      expect(documentElement).toEqual({ lang: 'ar', dir: 'rtl' })
      await setLocale('en', { remember: false })
      expect(documentElement).toEqual({ lang: 'en', dir: 'ltr' })
    } finally { vi.unstubAllGlobals() }
  })
  it('stands before the page is drawn: the app is mounted after the language is set', () => {
    const main = readFileSync(new URL('../main.ts', import.meta.url), 'utf8')
    expect(main.indexOf('setLocale(initialLocale()')).toBeGreaterThan(0)
    expect(main.indexOf('setLocale(initialLocale()')).toBeLessThan(main.indexOf('.mount('))
  })
})

describe('isolateParams', () => {
  it('wraps every parameter, in plural forms and nested messages too', () => {
    expect(isolateParams({ a: { b: 'x {name} y' }, c: '{n} a | {n} b' })).toEqual({ a: { b: `x ${FSI}{name}${PDI} y` }, c: `${FSI}{n}${PDI} a | ${FSI}{n}${PDI} b` })
  })
  it('leaves a message that isolates by itself alone', () => {
    const range = `${LRI}{from}-{to}${PDI} of {total}`
    expect(isolateParams(range)).toBe(`${LRI}{from}-{to}${PDI} of ${FSI}{total}${PDI}`)
  })
  it('every isolate of ar.json is closed', () => {
    const text = JSON.stringify(JSON.parse(readFileSync(new URL('../locales/ar.json', import.meta.url), 'utf8')))
    expect(text.match(/[\u2066-\u2068]/g)?.length).toBe(text.match(/\u2069/g)?.length)
  })
})

describe('texts in Arabic', () => {
  beforeAll(async () => { await setLocale('ar', { remember: false }) })
  afterAll(async () => { await setLocale('en', { remember: false }) })

  it('keep a name apart, also in the texts put together in a script', () => {
    expect(t('players.done_kick', { name: 'Kane!' })).toContain(`${FSI}Kane!${PDI}`)
    expect(iso('45 ms')).toBe(`${FSI}45 ms${PDI}`)
    expect(isoList(['a', 'b'])).toBe(`${FSI}a${PDI}، ${FSI}b${PDI}`)
    expect(iso('')).toBe('')
  })
  it('hold no such characters when they become a value: the name of a copied role, the reason sent to the game', () => {
    expect(t('roles.copyName', { name: 'Mod' })).toMatch(ISOLATE)
    expect(plainText(t('roles.copyName', { name: 'Mod' }))).toBe('Mod (نسخة)')
    const view = readFileSync(new URL('../views/admin/RoleEditView.vue', import.meta.url), 'utf8')
    expect(view).toContain("plainText(t('roles.copyName'")
    const reasons = ['teamkilling', 'spam', 'abuse', 'cheating', 'afk', 'rules'].map((r) => t(`players.reason_${r}`))
    for (const r of reasons) expect(r).not.toMatch(ISOLATE)
    expect(gameReason(reasons[3]!, t)).toBe('Cheating')
    expect(announceLine('kick', 'Kane', reasons[3]!)).not.toMatch(ISOLATE)
  })
  it('are copied without them: the clipboard gets the value alone', async () => {
    let got = ''
    await copyText('198.18.0.1', { clipboard: { writeText: async (x) => { got = x } }, document: {} as never, host: () => undefined })
    expect(got).toBe('198.18.0.1')
    const files = ['../components/Sensitive.vue', '../components/InviteLinkDialog.vue', '../components/SecretOnceDialog.vue', '../views/admin/ProvidersView.vue'].map((f) => readFileSync(new URL(f, import.meta.url), 'utf8'))
    for (const f of files) for (const [, arg] of f.matchAll(/copyText\(([^)]*)\)/g)) expect(arg).not.toMatch(/\b(t|iso|isoList)\(/)
  })
  it('are still masked in privacy mode', () => {
    for (const secret of ['198.18.12.7', '2001:db8::1:2', 'm5A7E91C0D4B2F338', '0x0110000100DEADBE', '76561198000000001', 'b9df0fd4-a4d3-d873-ef2e-a54dd862c470', 'a076c4156-3071']) {
      const shown = maskText(t('errors.rcon_error', { message: secret }))
      expect(shown, secret).not.toContain(secret)
      expect(shown, secret).toContain('••••••')
    }
  })
  it('write the digits of the game (0-9), in numbers, times and errors', () => {
    const at = '2026-03-04T05:06:07Z'
    for (const s of [fmtNumber(1234567), fmtDateTime(at), fmtDuration(at, '2026-03-04T06:11:07Z'), errorMessage({ code: 'second_factor_locked', params: { retryAfter: '36000' } })]) {
      expect(s).toMatch(/[0-9]/)
      expect(s).not.toMatch(/[٠-٩۰-۹]/)
    }
    expect(fmtDuration(at, '2026-03-04T06:11:07Z')).toMatch(/^1:05 /)
    expect(intlTag('de')).toBe('de')
  })
  it('show the day alone where a row is narrow', () => {
    const at = '2026-03-04T05:06:07Z'
    expect(fmtDay(at)).not.toMatch(/:|،|,/)
    expect(fmtDateTime(at).startsWith(fmtDay(at))).toBe(true)
  })
})

describe('all other languages', () => {
  it('get no isolating characters', async () => {
    for (const l of LOCALES.filter((x) => localeDir(x) === 'ltr')) {
      await loadLocale(l)
      expect(JSON.stringify(i18n.global.getLocaleMessage(l)), l).not.toMatch(ISOLATE)
    }
    expect(iso('Kane')).toBe('Kane')
    expect(isoList(['a', 'b'])).toBe('a, b')
    expect(isoList(['a', 'b'], ' · ')).toBe('a · b')
  })
})
