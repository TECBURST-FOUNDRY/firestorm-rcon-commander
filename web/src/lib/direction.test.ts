// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Arabic runs from right to left, so nothing in the interface may say "left" or "right" when it means "start" or "end":
// one physical class is enough to put a button on top of a text, and nobody who reads English sees it.
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const src = fileURLToPath(new URL('..', import.meta.url))

/** What may stay physical, and why. An entry that nothing uses any more fails too. */
const ALLOWED: [file: string, text: string, why: string][] = [
  ['style.css', 'background-position: right', 'the arrow of a select; the rule for [dir=rtl] stands next to it'],
  ['style.css', 'background-position: left', 'the same arrow, right to left'],
  ['lib/copyText.ts', "left: '0'", 'the helper field for copying is out of sight and 1 px wide'],
  ['lib/place.ts', 'left:', 'a popover is placed in pixels of the window; place() asks for the direction'],
]

// classes: ml-2, -mr-1, !pl-9, lg:left-0, text-left, border-l, rounded-tr-lg, float-right, scroll-ml-2 …; ids such as "pl-q" have no value
const VALUE = String.raw`(?:\d[\w./]*|\[[^\]]*\]|\([^)]*\)|auto|px|full)`
const CLASS = new RegExp(String.raw`(?<![\w-])(?:[\w\[\]=&>*.-]+:)*!?-?(?:(?:scroll-)?[mp][lr]-${VALUE}|(?:left|right)-${VALUE}|text-(?:left|right)|(?:float|clear|origin|object|bg)-(?:left|right)|border-[lr](?:-[\w\[\]()./-]+)?|rounded-(?:[lr]|[tb][lr])(?:-[\w\[\]()./]+)?)(?![\w-])`, 'g')
// CSS, scoped styles, :style objects and element.style
const PROPERTY = /(?<![\w-])(?:(?:margin|padding|border|scroll-margin|scroll-padding)-(?:left|right)[\w-]*\s*:|(?:margin|padding|border)(?:Left|Right)\w*\s*[:=]|border-(?:top|bottom)-(?:left|right)-radius\s*:|(?:text-align|float|clear)\s*:\s*(?:left|right)|textAlign\s*[:=]\s*['"](?:left|right)|background-position\s*:\s*(?:left|right)|(?:left|right)\s*:\s*(?:['"`-]|\.?\d|auto|calc|var))/g

const withoutComments = (s: string) => s.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|\s)\/\/.*$/gm, '$1')
const physical = (s: string) => [...withoutComments(s).matchAll(CLASS), ...withoutComments(s).matchAll(PROPERTY)].map((m) => m[0])

// "start" of an element is the start of its own direction: with dir="ltr", dir="auto", bdi or .mono a margin of its own lands
// on the wrong side in Arabic (with auto even on the side of the name in it). The margin belongs to an element around it.
const TAG = /<([A-Za-z][\w-]*)((?:"[^"]*"|'[^']*'|[^>"'])*)>/g
const ownSide = (s: string) => [...withoutComments(s).matchAll(TAG)].filter(([, tag, attrs]) => (/\sdir="(?:auto|ltr)"|\bmono\b/.test(attrs!) || /^(?:bdi|code|kbd|pre)$/.test(tag!))
  && /(?<![\w-])(?:[\w@[\]-]+:)*!?-?(?:m[se]|p[se]|start|end|border-[se]|rounded-[se])-[\w[(]/.test(attrs!)).map((m) => m[0])

const files = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter((f) => /\.(vue|css|ts)$/.test(f) && !/\.test\.ts$/.test(f) && !f.startsWith('mock'))

describe('direction', () => {
  it('knows physical classes and properties', () => {
    for (const bad of ['class="ml-2"', 'class="flex !pl-9"', "'lg:right-0'", 'class="-mr-1.5"', 'class="left-[4px]"', 'class="text-left"', 'class="border-l"', 'class="rounded-tr-lg"', 'class="max-lg:pr-(--x)"',
      'padding-right: 2rem', 'text-align: left', 'border-left-color: red', ':style="{ left: \'4px\' }"', 'right: 0', "el.style.marginLeft = '2px'", 'border-top-left-radius: 4px']) expect(physical(bad), bad).not.toEqual([])
  })
  it('leaves logical ones, ids and words alone', () => {
    for (const ok of ['class="ms-2 me-auto ps-9 pe-2 start-0 end-3 text-start border-s rounded-e-lg"', 'id="pl-q"', '`pl-row-${id}`', "import PanelLeft from 'x'", '// left: 4px', '<!-- ml-2 -->', 'max-lg:px-2 mx-auto inset-x-0', 'leftAt: string', 'copyright: 1', '.lucide-chevron-left']) expect(physical(ok), ok).toEqual([])
  })
  it('of every style is logical', () => {
    expect(files.length).toBeGreaterThan(80)
    const bad = files.flatMap((f) => physical(readFileSync(join(src, f), 'utf8')).filter((x) => !ALLOWED.some(([file, text]) => file === f && (x.startsWith(text) || text.startsWith(x)))).map((x) => `${f}: ${x}`))
    expect(bad, 'use ms- me- ps- pe- start- end- text-start text-end border-s rounded-s, margin-inline-start, inset-inline-start …').toEqual([])
  })
  it('no element with a direction of its own has a start or an end margin', () => {
    expect(ownSide('<span class="badge me-1" dir="ltr">')).toHaveLength(1)
    expect(ownSide('<code class="lg:ps-2">')).toHaveLength(1)
    expect(ownSide('<span class="me-1"><bdi dir="ltr">')).toEqual([])
    expect(files.filter((f) => f.endsWith('.vue')).flatMap((f) => ownSide(readFileSync(join(src, f), 'utf8')).map((x) => `${f}: ${x}`))).toEqual([])
  })
  it('allows nothing that is gone', () => {
    for (const [file, text] of ALLOWED) expect(readFileSync(join(src, file), 'utf8'), `${file}: ${text}`).toContain(text)
  })
})
