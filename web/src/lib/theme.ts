// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Light or dark: the user's own choice first, else what the system says. public/theme.js does the same before the first
// paint and must read the same keys (theme.test.ts runs both).
export type Theme = 'dark' | 'light'
export type ThemeMode = Theme | 'auto'
export const THEME_KEY = 'panel.themeMode'
/** Until v0.2.0. It was written on every start, so "dark" there is no choice; "light" is one. */
export const OLD_THEME_KEY = 'panel.theme'
export const LIGHT_QUERY = '(prefers-color-scheme: light)'

export const isThemeMode = (v: unknown): v is ThemeMode => v === 'auto' || v === 'light' || v === 'dark'
export function savedThemeMode(get: (k: string) => string | null): ThemeMode {
  const v = get(THEME_KEY)
  return isThemeMode(v) ? v : get(OLD_THEME_KEY) === 'light' ? 'light' : 'auto'
}
export const themeOf = (mode: ThemeMode, systemLight: boolean): Theme => (mode === 'auto' ? (systemLight ? 'light' : 'dark') : mode)
