// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { execFileSync } from 'node:child_process'
import { readdirSync } from 'node:fs'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import en from '../locales/en.json'
import { ERROR_CODES } from '../api'
import { detectLocale, i18n, LOCALES, loadLocale, matchTag, setLocale, type Locale } from './index'
import { pluralRules } from './plural'
import languages from './languages.json'

type Tree = Record<string, unknown>
// vue-i18n's generic types are too deep for the tests' dynamic messages: use a plain translate function
const mk = (opts: Record<string, unknown>) =>
  (
    createI18n({
      legacy: false,
      pluralRules: pluralRules as never,
      missingWarn: false,
      fallbackWarn: false,
      ...opts,
    } as never) as unknown as { global: { t: (k: string, a?: unknown, n?: number) => string } }
  ).global.t
const flat = (o: Tree, p = ''): [string, string][] =>
  Object.entries(o).flatMap(([k, v]) =>
    v && typeof v === 'object' ? flat(v as Tree, `${p}${k}.`) : [[`${p}${k}`, String(v)] as [string, string]],
  )
const files = import.meta.glob('../locales/*.json', { eager: true, import: 'default' }) as Record<string, Tree>
const messages = Object.fromEntries(
  Object.entries(files).map(([p, m]) => [p.replace(/.*\/(.+)\.json$/, '$1'), m]),
) as Record<string, Tree>
const base = flat(en as Tree)
  .map(([k]) => k)
  .sort()

describe('locales', () => {
  it('locale files are exactly the languages in languages.json', () => {
    expect(
      readdirSync(new URL('../locales', import.meta.url))
        .map((f) => f.replace('.json', ''))
        .sort(),
    ).toEqual([...LOCALES].sort())
  })
  for (const l of LOCALES) {
    it(`${l} has exactly the keys of en`, () =>
      expect(
        flat(messages[l]!)
          .map(([k]) => k)
          .sort(),
      ).toEqual(base))
  }
  it('has a message for every API error code', () => {
    const errs = (en as { errors: Record<string, string> }).errors
    for (const c of ERROR_CODES) expect(errs[c], c).toBeTruthy()
  })
  it('npm run i18n:check passes (keys, placeholders, plural forms)', () => {
    expect(() => execFileSync('node', ['scripts/i18n-check.mjs'], { stdio: 'pipe' })).not.toThrow()
  })
})

describe('every message compiles and renders in every locale', () => {
  for (const l of LOCALES) {
    it(l, () => {
      const t = mk({ locale: l, fallbackLocale: 'en', messages: { [l]: messages[l]!, en } })
      const args = { n: 5, name: 'N', tag: 'T', kind: 'K', zone: 'Z', total: 9, shown: 3, when: 'W', count: 2 }
      for (const [k] of flat(messages[l]!)) {
        const out = t(k, args, 5)
        expect(out, k).not.toBe(k)
        expect(out, k).not.toMatch(/\{\w+\}|\|/)
      }
    })
  }
})

describe('plural rules', () => {
  const pick = (l: 'ru' | 'pl' | 'ar', forms: string, ns: number[]) => {
    const t = mk({ locale: l, messages: { [l]: { k: forms } } })
    return ns.map((n) => t('k', { n }, n))
  }
  it('ru: one, few, many', () => {
    expect(pick('ru', 'a{n} | b{n} | c{n}', [0, 1, 2, 5, 11, 21, 22, 111, 112])).toEqual([
      'c0',
      'a1',
      'b2',
      'c5',
      'c11',
      'a21',
      'b22',
      'c111',
      'c112',
    ])
  })
  it('pl: one, few, many', () => {
    expect(pick('pl', 'a{n} | b{n} | c{n}', [0, 1, 2, 5, 12, 21, 22, 112])).toEqual([
      'c0',
      'a1',
      'b2',
      'c5',
      'c12',
      'c21',
      'b22',
      'c112',
    ])
  })
  it('ar: zero, one, two, few, many, other', () => {
    expect(pick('ar', 'z{n} | a{n} | b{n} | f{n} | m{n} | o{n}', [0, 1, 2, 3, 10, 11, 99, 100, 102, 103, 111])).toEqual(
      ['z0', 'a1', 'b2', 'f3', 'f10', 'm11', 'm99', 'o100', 'o102', 'f103', 'm111'],
    )
    expect(pick('ar', 'one | many {n}', [1, 2, 11, 0])).toEqual(['one', 'many 2', 'many 11', 'many 0'])
  })
  it('two-form special-case keys key on exactly 1 in ru and pl', () => {
    expect(pick('ru', 'one | many {n}', [1, 21, 0])).toEqual(['one', 'many 21', 'many 0'])
    expect(pick('pl', 'one | many {n}', [1, 2])).toEqual(['one', 'many 2'])
  })
  it('ja, ko and zh-CN have one form per message, ar six, ru and pl three; hi and the rest have two', () => {
    for (const [l, m] of Object.entries(languages))
      expect(m.forms, l).toBe(l === 'ar' ? 6 : l === 'ru' || l === 'pl' ? 3 : ['ja', 'ko', 'zh-CN'].includes(l) ? 1 : 2)
    const t = mk({ locale: 'ja', messages: { ja: { k: '{n}台' } } })
    expect(t('k', { n: 3 }, 3)).toBe('3台')
  })
  it('the real find.count of ru and pl use all three forms', () => {
    for (const l of ['ru', 'pl'] as const) {
      const t = mk({ locale: l, messages: { [l]: messages[l]! } })
      const out = [1, 2, 5].map((n) => t('find.count', { n }, n))
      expect(new Set(out).size, l).toBe(3)
    }
  })
})

describe('detectLocale', () => {
  it('prefers a stored valid choice', () => expect(detectLocale('fr', ['de-DE'])).toBe('fr'))
  it('uses the first supported browser language', () => expect(detectLocale(null, ['xx', 'it-IT', 'de'])).toBe('it'))
  it('falls back to English', () => expect(detectLocale('xx', ['xx-YY'])).toBe('en'))
  it('Chinese: zh, zh-CN, zh-Hans, zh-SG give zh-CN', () => {
    for (const t of ['zh', 'zh-CN', 'zh-cn', 'zh-Hans', 'zh-Hans-CN', 'zh-SG']) expect(matchTag(t), t).toBe('zh-CN')
  })
  it('Traditional Chinese is not served Simplified: the next language wins', () => {
    for (const t of ['zh-TW', 'zh-HK', 'zh-Hant', 'zh-Hant-TW']) expect(matchTag(t), t).toBeNull()
    expect(detectLocale(null, ['zh-TW', 'ja'])).toBe('ja')
  })
  it('Arabic: every country gives ar', () => {
    for (const t of ['ar', 'ar-EG', 'ar-SA', 'ar-MA']) expect(matchTag(t), t).toBe('ar')
  })
  it('Portuguese: pt and pt-PT give pt-BR', () => {
    for (const t of ['pt', 'pt-BR', 'pt-br', 'pt-PT']) expect(matchTag(t), t).toBe('pt-BR')
  })
  it('matches the other new languages by base tag', () => {
    expect(['ru-RU', 'pl-PL', 'tr-TR', 'ja-JP', 'ko-KR', 'hi-IN', 'en-GB', 'de-AT'].map(matchTag)).toEqual([
      'ru',
      'pl',
      'tr',
      'ja',
      'ko',
      'hi',
      'en',
      'de',
    ])
  })
})

describe('lazy loading', () => {
  const stub = (l: string) => Promise.resolve({ app: { name: `stub ${l}` } })
  it('only English is loaded up front', () => expect(i18n.global.availableLocales).toEqual(['en']))
  it('fetches a locale once, even for concurrent requests, and caches it', async () => {
    let calls = 0
    const load = (l: Locale) => {
      calls++
      return stub(l)
    }
    await Promise.all([loadLocale('ru', load), loadLocale('ru', load)])
    await loadLocale('ru', load)
    expect(calls).toBe(1)
    expect(i18n.global.availableLocales).toContain('ru')
  })
  it('switches only after the messages are in, and the latest request wins', async () => {
    const gate: Record<string, () => void> = {}
    const slow = (l: string) =>
      new Promise<Tree>((res) => {
        gate[l] = () => res({ app: { name: l } })
      })
    const a = setLocale('ja', { load: slow, remember: false })
    const b = setLocale('ko', { load: slow, remember: false })
    expect(i18n.global.locale.value).not.toBe('ja')
    gate.ko!()
    gate.ja!()
    expect(await b).toBe(true)
    expect(await a).toBe(false)
    expect(i18n.global.locale.value).toBe('ko')
  })
  it('a failed fetch rejects, leaves the language alone and can be retried', async () => {
    const before = i18n.global.locale.value
    await expect(setLocale('tr', { load: () => Promise.reject(new Error('net')), remember: false })).rejects.toThrow()
    expect(i18n.global.locale.value).toBe(before)
    expect(i18n.global.availableLocales).not.toContain('tr')
    await expect(setLocale('tr', { load: stub, remember: false })).resolves.toBe(true)
  })
  it('real locale chunks load through the glob', async () => {
    await loadLocale('pl')
    expect(i18n.global.t('nav.fleet', {}, { locale: 'pl' })).not.toBe('nav.fleet')
  })
})
