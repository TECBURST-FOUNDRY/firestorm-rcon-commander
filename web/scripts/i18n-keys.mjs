// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Collects static translation keys used in src (t('a.b'), $t('a.b')). Shared by i18n-check and tests.
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'

function walk(dir, out = []) {
  for (const f of readdirSync(dir)) {
    const p = join(dir, f)
    if (statSync(p).isDirectory()) walk(p, out)
    else if (/\.(vue|ts)$/.test(f) && !f.endsWith('.test.ts')) out.push(p)
  }
  return out
}

export function usedKeys(srcDir) {
  const keys = new Map()
  const re = /\b\$?t\(\s*(['"`])([a-zA-Z0-9_.]+)\1/g
  for (const file of walk(srcDir)) {
    const text = readFileSync(file, 'utf8')
    for (const m of text.matchAll(re)) keys.set(m[2], file)
  }
  return keys
}

/** Template literals like t(`state.${x}`) can't be checked statically: return their prefixes. */
export function dynamicPrefixes(srcDir) {
  const out = new Set()
  const re = /\bt\(\s*`([a-zA-Z0-9_.]+)\$\{/g
  for (const file of walk(srcDir)) for (const m of readFileSync(file, 'utf8').matchAll(re)) out.add(m[1])
  return out
}

export function flatten(obj, prefix = '', out = {}) {
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') flatten(v, key, out)
    else out[key] = v
  }
  return out
}

/** Keys that stand twice in the same object of a JSON text (dotted path). The text must be valid JSON. */
export function duplicateKeys(text) {
  const out = []
  const stack = [] // one entry per open object: its keys and the key it hangs on
  let last = ''
  for (const m of text.matchAll(/"((?:[^"\\]|\\.)*)"(\s*:)?|[{}]/g)) {
    if (m[0] === '{') stack.push({ name: last, keys: new Set() })
    else if (m[0] === '}') stack.pop()
    else if (m[2]) {
      last = m[1]
      const top = stack.at(-1)
      if (top.keys.has(last)) out.push([...stack.slice(1).map((s) => s.name), last].join('.'))
      top.keys.add(last)
    }
  }
  return out
}
