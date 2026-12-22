// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import './lib/setupCodeBoot' // first: takes the setup code out of the address before the router reads it
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { router } from './router'
import { i18n, initialLocale, setLocale } from './i18n'
import { initApi } from './api'
import './style.css'

async function boot() {
  // messages first, so the first paint is already in the right language
  await Promise.all([initApi(), setLocale(initialLocale(), { remember: false }).catch(() => undefined)])
  createApp(App).use(createPinia()).use(i18n).use(router).mount('#app')
}
void boot()
