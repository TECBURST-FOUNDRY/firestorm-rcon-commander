// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { backClosesDialog, dialogOpened } from './openDialogs'

const page = { render: () => null }
const settle = () => new Promise((r) => setTimeout(r, 5))
let router: Router
beforeEach(async () => {
  router = createRouter({
    history: createMemoryHistory(),
    routes: ['/', '/a', '/b'].map((path) => ({ path, component: page })),
  })
  backClosesDialog(router)
  await router.push('/a')
  await router.push('/b')
})
const back = async () => {
  router.back()
  await settle()
}
const at = () => [router.currentRoute.value.path, router.options.history.location]

describe('backClosesDialog', () => {
  it('leaves the page when nothing is open', async () => {
    await back()
    expect(at()).toEqual(['/a', '/a'])
  })
  it('closes the dialog and stays, the next step back leaves', async () => {
    let gone = () => {}
    const close = vi.fn(() => gone())
    gone = dialogOpened(close)
    await back()
    expect(close).toHaveBeenCalledOnce()
    expect(at()).toEqual(['/b', '/b'])
    await back()
    expect(at()).toEqual(['/a', '/a'])
  })
  it('closes only the newest of two', async () => {
    const first = vi.fn()
    const goneFirst = dialogOpened(first)
    let goneSecond = () => {}
    const second = vi.fn(() => goneSecond())
    goneSecond = dialogOpened(second)
    await back()
    expect([first.mock.calls.length, second.mock.calls.length]).toEqual([0, 1])
    goneFirst()
  })
  it('does not stop a link in the dialog', async () => {
    const close = vi.fn()
    const gone = dialogOpened(close)
    await router.push('/')
    expect(at()).toEqual(['/', '/'])
    expect(close).not.toHaveBeenCalled()
    gone()
  })
})

describe('topDialog', () => {
  it('is the dialog opened last, and the one below it when that one goes', async () => {
    const { topDialog, onDialogsChange } = await import('./openDialogs')
    const a = { id: 'a' } as unknown as HTMLElement
    const b = { id: 'b' } as unknown as HTMLElement
    const seen: (HTMLElement | undefined)[] = []
    const stop = onDialogsChange(() => seen.push(topDialog()))
    expect(topDialog()).toBeUndefined()
    const goneA = dialogOpened(() => {}, a)
    const goneB = dialogOpened(() => {}, b)
    expect(topDialog()).toBe(b)
    goneB()
    expect(topDialog()).toBe(a)
    goneA()
    expect(topDialog()).toBeUndefined()
    stop()
    expect(seen).toEqual([a, b, a, undefined])
  })
})
