// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it, vi } from 'vitest'
import { copyText, type CopyEnv } from './copyText'

/** A page that can append elements, select them and run execCommand. `copyWorks`: whether the browser lets it. */
function fakePage(copyWorks: boolean, inDialog = false) {
  const log: string[] = []
  const mk = (name: string) => {
    const node: Record<string, unknown> = {
      name,
      style: {},
      value: '',
      parent: null as unknown,
      setAttribute() {},
      focus() {
        log.push(`focus ${name}`)
      },
      select() {
        log.push('select')
      },
      setSelectionRange() {},
      remove() {
        log.push(`remove ${name}`)
      },
      appendChild(c: { parent: unknown; name: string }) {
        c.parent = node
        log.push(`append ${c.name} to ${name}`)
      },
    }
    return node
  }
  const body = mk('body')
  const dialog = mk('dialog')
  const active = { closest: () => (inDialog ? dialog : null), focus: vi.fn() }
  let selected = ''
  const doc = {
    body,
    activeElement: active,
    createElement: () => {
      const t = mk('textarea')
      const sel = t.select as () => void
      t.select = () => {
        sel.call(t)
        selected = String(t.value)
      }
      return t
    },
    execCommand: (c: string) => {
      log.push(`exec ${c}`)
      return copyWorks && c === 'copy' && selected !== ''
    },
    getSelection: () => ({ rangeCount: 0, removeAllRanges() {}, addRange() {} }),
  }
  return { doc: doc as unknown as CopyEnv['document'], log, dialog, active }
}

describe('copyText', () => {
  it('uses the clipboard when there is one', async () => {
    const writeText = vi.fn(async () => {})
    const p = fakePage(true)
    expect(await copyText('abc', { clipboard: { writeText }, document: p.doc, host: () => undefined })).toBe(true)
    expect(writeText).toHaveBeenCalledWith('abc')
    expect(p.log).toEqual([])
  })
  it('over plain http (no navigator.clipboard) selects a temporary field and copies by execCommand', async () => {
    const p = fakePage(true)
    expect(await copyText('10.0.0.5', { document: p.doc, host: () => undefined })).toBe(true)
    expect(p.log).toContain('exec copy')
    expect(p.log).toContain('remove textarea') // nothing is left behind
  })
  it('puts the field inside the open dialog: outside it, the page is inert and nothing there can be copied', async () => {
    const p = fakePage(true, true)
    expect(await copyText('x', { document: p.doc, host: () => undefined })).toBe(true)
    expect(p.log).toContain('append textarea to dialog')
    const q = fakePage(true, false)
    const top = { name: 'topdialog', appendChild: vi.fn() }
    await copyText('x', {
      document: q.doc,
      host: () =>
        ({ ...top, appendChild: (c: { name: string }) => q.log.push(`append ${c.name} to top`) }) as unknown as Element,
    })
    expect(q.log).toContain('append textarea to top')
  })
  it('falls back when the clipboard refuses', async () => {
    const p = fakePage(true)
    const writeText = vi.fn(async () => {
      throw new Error('denied')
    })
    expect(await copyText('x', { clipboard: { writeText }, document: p.doc, host: () => undefined })).toBe(true)
  })
  it('is false when even that fails, so the caller can say so', async () => {
    const p = fakePage(false)
    expect(await copyText('x', { document: p.doc, host: () => undefined })).toBe(false)
    expect(p.log).toContain('remove textarea')
  })
})
