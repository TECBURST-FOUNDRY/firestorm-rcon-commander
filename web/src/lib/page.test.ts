// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { effectScope, nextTick, ref } from 'vue'
import { describe, expect, it } from 'vitest'
import { customTitle, usePageTitle } from './page'
import { usePicked } from './usePicked'

const page = (title: () => string | undefined) => {
  const s = effectScope()
  s.run(() => usePageTitle(title))
  return s
}

describe('usePageTitle', () => {
  it('follows the data and goes with the page', async () => {
    const name = ref<string>()
    const a = page(() => name.value)
    expect(customTitle.value).toBe('')
    name.value = 'Server 1'
    await nextTick()
    expect(customTitle.value).toBe('Server 1')
    a.stop()
    expect(customTitle.value).toBe('')
  })
  it('a page that ends after the next one began does not clear its title', async () => {
    const old = ref('Old')
    const a = page(() => old.value)
    const b = page(() => 'New')
    old.value = 'Old, renamed'
    await nextTick()
    expect(customTitle.value).toBe('New')
    a.stop()
    expect(customTitle.value).toBe('New')
    b.stop()
    expect(customTitle.value).toBe('')
  })
})

describe('usePicked', () => {
  it('opens with an item and closes by the dialog', () => {
    const { item, open } = usePicked<string>()
    expect(open.value).toBe(false)
    item.value = 'a'
    expect(open.value).toBe(true)
    open.value = false
    expect(item.value).toBe(null)
  })
  it('closes the sheet before the action runs, and runs nothing without an item', () => {
    const { item, open, then } = usePicked<string>()
    const seen: [string, boolean][] = []
    then((x) => seen.push([x, open.value]))
    item.value = 'a'
    then((x) => seen.push([x, open.value]))
    expect(seen).toEqual([['a', false]])
  })
})
