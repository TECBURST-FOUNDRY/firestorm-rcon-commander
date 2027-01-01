// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Safari on iOS keeps the 0% basis of `flex-1` when a column gets its height from its content (a <dialog> with only a
// max-height): the body counts as 0 high and the sheet opens as a strip with nothing but its title. `flex-auto` starts
// at the content height and still shrinks and scrolls. Other engines show no difference, so the source is checked.
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const src = fileURLToPath(new URL('..', import.meta.url))
const files = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter((f) => f.endsWith('.vue'))
const collapses = (cls: string) => {
  const c = cls.split(/\s+/)
  return c.includes('min-h-0') && c.includes('flex-1')
}

describe('shrinking flex children', () => {
  it('knows the pattern', () => {
    expect(collapses('min-h-0 flex-1 overflow-y-auto')).toBe(true)
    expect(collapses('min-h-0 flex-auto overflow-y-auto')).toBe(false)
    expect(collapses('min-w-0 flex-1')).toBe(false)
  })
  it('use flex-auto with min-h-0, never flex-1', () => {
    expect(files.length).toBeGreaterThan(20)
    const bad = files.flatMap((f) =>
      [...readFileSync(join(src, f), 'utf8').matchAll(/class="([^"]*)"/g)]
        .filter((m) => collapses(m[1]!))
        .map((m) => `${f}: ${m[1]}`),
    )
    expect(bad).toEqual([])
  })
})
