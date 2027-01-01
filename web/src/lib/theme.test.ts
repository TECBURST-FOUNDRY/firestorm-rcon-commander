// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { savedThemeMode, themeOf } from './theme'

const boot = readFileSync(new URL('../../public/theme.js', import.meta.url), 'utf8')
/** What public/theme.js puts on the page before the app starts. */
function firstPaint(store: Record<string, string>, systemLight: boolean) {
  const html = { dataset: {} as Record<string, string> }
  let bar = ''
  // eslint-disable-next-line @typescript-eslint/no-implied-eval -- runs our own public/theme.js as the page does
  new Function('localStorage', 'matchMedia', 'document', boot)(
    { getItem: (k: string) => store[k] ?? null },
    () => ({ matches: systemLight }),
    {
      documentElement: html,
      querySelector: () => ({
        setAttribute: (_: string, v: string) => {
          bar = v
        },
      }),
    },
  )
  return [html.dataset.theme, bar]
}

describe('theme', () => {
  const cases: [string, Record<string, string>, boolean, string][] = [
    ['nothing saved, light system', {}, true, 'light'],
    ['nothing saved, dark system', {}, false, 'dark'],
    ['the choice wins over the system', { 'panel.themeMode': 'dark' }, true, 'dark'],
    ['the choice wins over the system', { 'panel.themeMode': 'light' }, false, 'light'],
    ['automatic follows the system', { 'panel.themeMode': 'auto', 'panel.theme': 'light' }, false, 'dark'],
    ['old key: light was a choice', { 'panel.theme': 'light' }, false, 'light'],
    ['old key: dark was only the default', { 'panel.theme': 'dark' }, true, 'light'],
    ['rubbish counts as nothing', { 'panel.themeMode': 'x' }, true, 'light'],
  ]
  it.each(cases)('%s', (_name, store, systemLight, want) => {
    expect(
      themeOf(
        savedThemeMode((k) => store[k] ?? null),
        systemLight,
      ),
    ).toBe(want)
    expect(firstPaint(store, systemLight)).toEqual([want, want === 'light' ? '#f4f5f7' : '#0c0f13'])
  })
})
