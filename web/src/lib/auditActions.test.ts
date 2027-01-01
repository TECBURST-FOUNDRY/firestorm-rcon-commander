// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { AUDIT_ACTIONS, auditActionKey } from './rbacUi'

// internal/audit/actions_test.go keeps this file equal to the Go constants.
const codes = JSON.parse(
  readFileSync(new URL('../../../internal/audit/testdata/actions.json', import.meta.url), 'utf8'),
) as string[]
const locales = JSON.parse(readFileSync(new URL('../i18n/languages.json', import.meta.url), 'utf8')) as Record<
  string,
  unknown
>

describe('audit actions', () => {
  it('the filter lists every action of the Go list', () => {
    expect([...AUDIT_ACTIONS].sort()).toEqual([...codes].sort())
  })
  it('every action has a plain name in every language', () => {
    for (const l of Object.keys(locales)) {
      const audit = (
        JSON.parse(readFileSync(new URL(`../locales/${l}.json`, import.meta.url), 'utf8')) as {
          audit: Record<string, string>
        }
      ).audit
      for (const c of codes) expect(audit[auditActionKey(c).slice('audit.'.length)], `${l} ${c}`).toBeTruthy()
    }
  })
})
