// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Apply the theme before first paint: the user's choice, else the system's
// setting. Same rules and keys as src/lib/theme.ts. A separate file, not an
// inline script: the CSP has no 'unsafe-inline'.
;(function () {
  var mode = null,
    old = null
  try {
    mode = localStorage.getItem('panel.themeMode')
    old = localStorage.getItem('panel.theme')
  } catch (e) {}
  if (mode !== 'auto' && mode !== 'light' && mode !== 'dark') mode = old === 'light' ? 'light' : 'auto'
  var theme = mode !== 'auto' ? mode : matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
  document.documentElement.dataset.theme = theme
  // Keep in step with --bg in style.css and with the manifest (dark: #0c0f13).
  document.querySelector('meta[name="theme-color"]').setAttribute('content', theme === 'light' ? '#f4f5f7' : '#0c0f13')
})()
