// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../api'
import type { AuthMe, Transport } from '../api'
import { useAuth } from './auth'
import { useChatReview } from './chatReview'

const me = (): AuthMe => ({ user: 'u', userId: 'u', displayName: 'u', initialPassword: false, globalPermissions: [], allPermissions: [], servers: { s1: ['chat.review'] }, provider: 'local', waiting: false, stage: 'full', twoFactor: false, twoFactorRequired: false, breakGlass: false, token: false, chatModeration: true, ban: { all: false, tags: [], typed: { all: false, tags: [] } } })

/** a server whose count of open messages is `now.n` and whose answers can be held back */
function server() {
  const held: (() => void)[] = []
  const now = { n: 8, hold: false }
  setTransport({
    request: async () => {
      const open = now.n
      if (now.hold) await new Promise<void>((r) => held.push(r))
      return { items: [], total: 0, open }
    },
    requestPaged: async () => ({ items: [], total: 0 }), stream: () => ({ close() {} }),
  } as unknown as Transport)
  return { now, release: () => held.splice(0).forEach((r) => r()) }
}
const settle = () => new Promise((r) => setTimeout(r, 0))

describe('the number of messages to decide (tab of the page and badge of the menu are one value)', () => {
  beforeEach(() => { setActivePinia(createPinia()); useAuth().me = me() })

  it('goes down at once with a decision on an open message, and the server confirms it', async () => {
    const s = server()
    const r = useChatReview()
    await r.refresh()
    expect(r.open).toBe(8)
    s.now.n = 7
    r.decided(true)
    expect(r.open).toBe(7)
    await settle()
    expect(r.open).toBe(7)
  })
  it('does not go down for a message that was not counted (more messages, a changed decision)', async () => {
    const s = server()
    const r = useChatReview()
    await r.refresh()
    r.decided(false)
    expect(r.open).toBe(8)
    await settle()
    expect(r.open).toBe(s.now.n)
  })
  it('drops a count that was asked for before the decision, from the list as well as from the badge poll', async () => {
    const s = server()
    const r = useChatReview()
    await r.refresh()
    const listStarted = r.generation
    s.now.hold = true
    const slow = r.refresh() // asked before the decision, answers after it with the old 8
    s.now.hold = false
    s.now.n = 7
    r.decided(true)
    await settle()
    r.set(8, listStarted) // the list answered late with an old count
    s.release()
    await slow
    expect(r.open).toBe(7)
  })
})
