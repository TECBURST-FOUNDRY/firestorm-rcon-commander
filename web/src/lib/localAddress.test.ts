// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { isLocalHost } from './localAddress'

describe('isLocalHost', () => {
  it('this PC and home networks are local', () => {
    for (const h of [
      'localhost',
      '127.0.0.1',
      '[::1]',
      '192.168.1.20',
      '10.0.0.5',
      '172.16.0.1',
      '172.31.255.1',
      'pc.local',
      'app.localhost',
    ])
      expect(isLocalHost(h), h).toBe(true)
  })
  it('public names and addresses are not', () => {
    for (const h of ['commander.example.com', '8.8.8.8', '172.32.0.1', '192.169.0.1', '', 'localhost.example.com'])
      expect(isLocalHost(h), h).toBe(false)
  })
})
