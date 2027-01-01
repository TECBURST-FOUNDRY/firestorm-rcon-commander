// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { currentLocale, errorMessage, setLocale, t, type Locale } from '../i18n'
import { isChunkError } from '../lib/staleBuild'
import { LIGHT_QUERY, savedThemeMode, THEME_KEY, themeOf, type ThemeMode } from '../lib/theme'
import { useToasts } from './toast'

const get = (k: string) => {
  try {
    return localStorage.getItem(k)
  } catch {
    return null
  }
}
const set = (k: string, v: string) => {
  try {
    localStorage.setItem(k, v)
  } catch {
    /* ignore */
  }
}

export const usePrefs = defineStore('prefs', () => {
  const system = window.matchMedia(LIGHT_QUERY)
  const systemLight = ref(system.matches)
  // the store lives as long as the page, so the listener does too
  system.addEventListener('change', () => {
    systemLight.value = system.matches
  })
  const themeMode = ref<ThemeMode>(savedThemeMode(get))
  const theme = computed(() => themeOf(themeMode.value, systemLight.value))
  const privacy = ref(get('panel.privacy') === '1')
  const locale = ref<Locale>(currentLocale())

  watch(
    theme,
    (v) => {
      document.documentElement.dataset.theme = v
      // Browser bar colour; the same two values as --bg in style.css.
      document.querySelector('meta[name="theme-color"]')?.setAttribute('content', v === 'light' ? '#f4f5f7' : '#0c0f13')
    },
    { immediate: true },
  )
  watch(themeMode, (v) => set(THEME_KEY, v))
  watch(privacy, (v) => set('panel.privacy', v ? '1' : '0'))
  /** Load the language first, then switch: no flash of message keys. The old language stays when the fetch fails. */
  async function chooseLocale(l: Locale) {
    try {
      if (await setLocale(l)) locale.value = l
    } catch (e) {
      useToasts().error(isChunkError(e) ? t('boot.loadFailed') : errorMessage(e))
    } // an old tab: the file of the language is gone; no reload, the person's input stays
  }

  const toggleTheme = () => {
    themeMode.value = theme.value === 'dark' ? 'light' : 'dark'
  }
  const togglePrivacy = () => {
    privacy.value = !privacy.value
  }
  return { theme, themeMode, privacy, locale, chooseLocale, toggleTheme, togglePrivacy }
})
