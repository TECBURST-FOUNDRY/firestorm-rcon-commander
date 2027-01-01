// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref, watch } from 'vue'
import { useCrossing } from './crossing'

describe('the window crosses the width of the desktop', () => {
  function page(isWide: boolean) {
    const wide = ref(isWide)
    const q = ref('')
    const typed = vi.fn()
    const c = effectScope().run(() => {
      const x = useCrossing(wide, {
        give: () => q.value,
        take: () => {
          q.value = 'from the table'
        },
      })
      watch(q, () => {
        if (!x.quiet()) typed()
      })
      return x
    })!
    return { wide, q, typed, ...c }
  }
  it('takes over the state of the table without counting it as typing, which would go to page 1', async () => {
    const p = page(true)
    p.wide.value = false
    await nextTick()
    await nextTick()
    expect(p.q.value).toBe('from the table')
    expect(p.typed).not.toHaveBeenCalled()
    p.q.value = 'Dave'
    await nextTick()
    expect(p.typed).toHaveBeenCalledTimes(1)
  })
  it('hands the state of the phone to the table that comes, and to no later one', async () => {
    const p = page(false)
    p.q.value = 'Nova12'
    await nextTick()
    const seen: unknown[] = []
    watch(
      p.wide,
      () => {
        seen.push(p.start.value)
      },
      { flush: 'post' },
    )
    p.wide.value = true
    await nextTick()
    await nextTick()
    expect(seen).toEqual(['Nova12'])
    expect(p.start.value).toBeUndefined()
  })
  it('is quiet while the table is shown', () =>
    expect([page(true).quiet(), page(false).quiet()]).toEqual([true, false]))
})
