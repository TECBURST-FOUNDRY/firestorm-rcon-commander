// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { redactText } from './index'

// The backend (internal/privacy) is tested against the same file.
const cases = JSON.parse(
  readFileSync(new URL('../../../internal/privacy/testdata/redact.json', import.meta.url), 'utf8'),
) as { name: string; in: string; out: string }[]

describe('mock redaction matches the backend', () => {
  for (const c of cases) it(c.name, () => expect(redactText(c.in)).toBe(c.out))
})
