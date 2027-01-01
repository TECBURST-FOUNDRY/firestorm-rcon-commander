// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Fails on missing or extra keys across all locale files, on placeholder
// mismatches (between the plural forms of one text too), on a wrong number of plural forms, and on static keys used in
// src/ that en.json does not define. Optional arguments limit the locales
// checked (node scripts/i18n-check.mjs ru pl); the list of locales and their
// plural form counts live in src/i18n/languages.json.
import { readFileSync } from 'node:fs'
import { duplicateKeys, dynamicPrefixes, flatten, usedKeys } from './i18n-keys.mjs'
import { DYNAMIC_KEYS } from './i18n-dynamic.mjs'

const META = JSON.parse(readFileSync(new URL('../src/i18n/languages.json', import.meta.url), 'utf8'))
const ALL = Object.keys(META)
const only = process.argv.slice(2)
const LOCALES = only.length ? ['en', ...only.filter((l) => l !== 'en')] : ALL
// keys whose two English forms are "special case | general case", not singular | plural
const TWO_CASE_KEYS = ['reach.allHint']
const raw = (l) => readFileSync(new URL(`../src/locales/${l}.json`, import.meta.url), 'utf8')
const load = (l) => flatten(JSON.parse(raw(l)))
const data = Object.fromEntries(LOCALES.map((l) => [l, load(l)]))
const en = data.en
let bad = 0
const fail = (m) => {
  console.error(m)
  bad++
}
const ph = (s) => [...new Set([...String(s).matchAll(/\{(\w+)\}/g)].map((m) => m[1]))].sort().join(',')
const phs = (s) => [...String(s).matchAll(/\{(\w+)\}/g)].map((m) => m[1])
const forms = (s) => String(s).split(' | ').length

// JSON.parse keeps the last of two equal keys without a word, so the other text is never shown
for (const l of LOCALES) for (const k of duplicateKeys(raw(l))) fail(`[${l}] key defined twice: ${k}`)
for (const l of LOCALES.slice(1)) {
  for (const k of Object.keys(en)) if (!(k in data[l])) fail(`[${l}] missing key: ${k}`)
  for (const k of Object.keys(data[l])) if (!(k in en)) fail(`[${l}] extra key: ${k}`)
  for (const k of Object.keys(en))
    if (k in data[l] && ph(en[k]) !== ph(data[l][k]))
      fail(`[${l}] placeholders differ for ${k}: {${ph(en[k])}} vs {${ph(data[l][k])}}`)
  for (const k of Object.keys(en)) {
    if (!(k in data[l]) || !String(en[k]).includes(' | ')) continue
    const want = TWO_CASE_KEYS.includes(k) ? Math.min(2, META[l].forms) : META[l].forms
    if (forms(data[l][k]) !== want)
      fail(`[${l}] ${k} needs ${want} plural form(s) separated by " | ", has ${forms(data[l][k])}`)
  }
  // A form without a {placeholder} that the others have hides a name or a number. Only a form for one fixed number may leave
  // out {n}: zero, one and two of a language with six forms, and the special case of TWO_CASE_KEYS.
  for (const [k, v] of Object.entries(data[l])) {
    const fixed = TWO_CASE_KEYS.includes(k) ? 1 : META[l].forms === 6 ? 3 : 0
    String(v)
      .split(' | ')
      .forEach((form, i) => {
        const gone = phs(v).filter((x) => !phs(form).includes(x) && !(x === 'n' && i < fixed))
        if (gone.length) fail(`[${l}] ${k}: plural form ${i + 1} has no {${[...new Set(gone)].join('}, {')}}`)
      })
  }
  for (const [k, v] of Object.entries(data[l])) if (typeof v !== 'string' || !v.trim()) fail(`[${l}] empty value: ${k}`)
}
const srcDir = new URL('../src', import.meta.url).pathname
for (const [k, file] of usedKeys(srcDir)) if (!(k in en)) fail(`used but not defined in en.json: ${k} (${file})`)
for (const k of DYNAMIC_KEYS) if (!(k in en)) fail(`dynamic key not defined in en.json: ${k}`)
const covered = [...dynamicPrefixes(srcDir)]
for (const p of covered)
  if (!DYNAMIC_KEYS.some((k) => k.startsWith(p))) fail(`dynamic prefix "${p}" has no entry in scripts/i18n-dynamic.mjs`)

if (bad) {
  console.error(`\ni18n check failed: ${bad} problem(s)`)
  process.exit(1)
}
console.log(`i18n ok: ${Object.keys(en).length} keys in ${LOCALES.length} locales`)
