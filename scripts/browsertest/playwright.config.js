// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors
import { defineConfig } from '@playwright/test'

// Waits end at a state; these limits are for a busy runner only. No retries: a test that is green at the second try hides
// something. No traces and no automatic pictures: they would hold what was typed into the password fields.
export default defineConfig({
  testMatch: 'panel.spec.js',
  outputDir: 'out/playwright',
  reporter: 'list',
  workers: 1,
  retries: 0,
  forbidOnly: true,
  timeout: 90_000,
  use: { actionTimeout: 30_000, navigationTimeout: 30_000 },
  expect: { timeout: 30_000 },
})
