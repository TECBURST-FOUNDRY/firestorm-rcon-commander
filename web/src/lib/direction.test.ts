// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Arabic runs from right to left, so nothing in the interface may say "left" or "right" when it means "start" or "end":
// one physical class is enough to put a button on top of a text, and nobody who reads English sees it.
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { createSSRApp, h, type Component } from 'vue'
import { renderToString } from 'vue/server-renderer'
import * as icons from '@lucide/vue'

const src = fileURLToPath(new URL('..', import.meta.url))

/** What may stay physical, and why. An entry that nothing uses any more fails too. */
const ALLOWED: [file: string, text: string, why: string][] = [
  ['style.css', 'background-position: right', 'the arrow of a select; the rule for [dir=rtl] stands next to it'],
  ['style.css', 'background-position: left', 'the same arrow, right to left'],
  [
    'style.css',
    'translateX(18',
    'the knob of a switch; transforms know no start, the rule for [dir=rtl] stands next to it',
  ],
  ['style.css', 'translateX(-18', 'the same knob, right to left'],
  ['lib/copyText.ts', "left: '0'", 'the helper field for copying is out of sight and 1 px wide'],
  ['lib/place.ts', 'style.left =', 'a popover is placed in pixels of the window; place() asks for the direction'],
]

// classes: ml-2, -mr-1, !pl-9, lg:left-0, text-left, border-l, rounded-tr-lg, float-right, scroll-ml-2 …; ids such as "pl-q" have no value
const VALUE = String.raw`(?:\d[\w./]*|\[[^\]]*\]|\([^)]*\)|auto|px|full)`
const CLASS = new RegExp(
  String.raw`(?<![\w-])(?:[\w\[\]=&>*.-]+:)*!?-?(?:(?:scroll-)?[mp][lr]-${VALUE}|(?:left|right)-${VALUE}|text-(?:left|right)|(?:float|clear|origin|object|bg)-(?:left|right)|bg-(?:linear|gradient)-to-[tb]?[lr]|translate-x-${VALUE}|border-[lr](?:-[\w\[\]()./-]+)?|rounded-(?:[lr]|[tb][lr])(?:-[\w\[\]()./]+)?)(?![\w-])`,
  'g',
)
// CSS, scoped styles, :style objects and element.style
const PROPERTY =
  /(?<![\w-])(?:(?:margin|padding|border|scroll-margin|scroll-padding)-(?:left|right)[\w-]*\s*:|(?:margin|padding|border)(?:Left|Right)\w*\s*[:=]|border-(?:top|bottom)-(?:left|right)-radius\s*:|(?:text-align|float|clear)\s*:\s*(?:left|right)|textAlign\s*[:=]\s*['"](?:left|right)|background-position\s*:\s*(?:left|right)|(?:left|right)\s*:\s*(?:['"`-]|\.?\d|auto|calc|var)|style\.(?:left|right)\s*=(?!=)|translateX?\(\s*-?[\d.]*[1-9])/g
// margin: 0 4px 0 8px; four values whose second and fourth differ. Of border-radius: four corners that are not the same on both sides.
const SHORTHAND = /(?<![\w-])(margin|padding|inset|border-width|border-radius)\s*:\s*([^;{}"'/]+)/g
const uneven = (s: string) =>
  [...s.matchAll(SHORTHAND)]
    .filter(([, name, value]) => {
      const v =
        value!
          .replace(/!important/, '')
          .trim()
          .match(/(?:[\w-]*\([^)]*\)|[^\s()]+)/g) ?? []
      return name === 'border-radius'
        ? (v.length === 4 && (v[0] !== v[1] || v[2] !== v[3])) || (v.length > 1 && v.length < 4 && v[0] !== v[1])
        : v.length === 4 && v[1] !== v[3]
    })
    .map((m) => m[0])

const withoutComments = (s: string) =>
  s
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|\s)\/\/.*$/gm, '$1')
const physical = (s: string) =>
  [...withoutComments(s).matchAll(CLASS), ...withoutComments(s).matchAll(PROPERTY)]
    .map((m) => m[0])
    .concat(uneven(withoutComments(s)))

// "start" of an element is the start of its own direction: with dir="ltr", dir="auto", bdi or .mono a margin of its own lands
// on the wrong side in Arabic (with auto even on the side of the name in it). The margin belongs to an element around it.
const TAG = /<([A-Za-z][\w-]*)((?:"[^"]*"|'[^']*'|[^>"'])*)>/g
const ownSide = (s: string) =>
  [...withoutComments(s).matchAll(TAG)]
    .filter(
      ([, tag, attrs]) =>
        (/\sdir="(?:auto|ltr)"|\bmono\b/.test(attrs!) || /^(?:bdi|code|kbd|pre)$/.test(tag!)) &&
        /(?<![\w-])(?:[\w@[\]-]+:)*!?-?(?:m[se]|p[se]|start|end|border-[se]|rounded-[se])-[\w[(]/.test(attrs!),
    )
    .map((m) => m[0])

const files = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter(
  (f) => /\.(vue|css|ts)$/.test(f) && !/\.test\.ts$/.test(f) && !f.startsWith('mock'),
)

describe('direction', () => {
  it('knows physical classes and properties', () => {
    for (const bad of [
      'class="ml-2"',
      'class="flex !pl-9"',
      "'lg:right-0'",
      'class="-mr-1.5"',
      'class="left-[4px]"',
      'class="text-left"',
      'class="border-l"',
      'class="rounded-tr-lg"',
      'class="max-lg:pr-(--x)"',
      'padding-right: 2rem',
      'text-align: left',
      'border-left-color: red',
      ':style="{ left: \'4px\' }"',
      'right: 0',
      "el.style.marginLeft = '2px'",
      'border-top-left-radius: 4px',
      'margin: 0 4px 0 8px',
      'inset: 0 auto 0 0',
      'border-radius: 8px 0 0 8px',
      'border-radius: 8px 0',
      'class="translate-x-2"',
      'class="-translate-x-1/2"',
      'class="bg-linear-to-r"',
      'class="bg-gradient-to-tl"',
      'transform: translateX(18px)',
      'el.style.left = x',
    ])
      expect(physical(bad), bad).not.toEqual([])
  })
  it('leaves logical ones, ids and words alone', () => {
    for (const ok of [
      'class="ms-2 me-auto ps-9 pe-2 start-0 end-3 text-start border-s rounded-e-lg"',
      'id="pl-q"',
      '`pl-row-${id}`',
      "import PanelLeft from 'x'",
      '// left: 4px',
      '<!-- ml-2 -->',
      'max-lg:px-2 mx-auto inset-x-0',
      'leftAt: string',
      'copyright: 1',
      '.lucide-chevron-left',
      'margin: 0 4px 2px',
      'padding: 1px 2px 3px 2px',
      'border-radius: 8px 8px 0 0',
      'translate-y-1',
      'bg-linear-to-b',
      'inset: 0',
      'translateY(4px)',
    ])
      expect(physical(ok), ok).toEqual([])
  })
  it('of every style is logical', () => {
    expect(files.length).toBeGreaterThan(80)
    const bad = files.flatMap((f) =>
      physical(readFileSync(join(src, f), 'utf8'))
        .filter((x) => !ALLOWED.some(([file, text]) => file === f && (x.startsWith(text) || text.startsWith(x))))
        .map((x) => `${f}: ${x}`),
    )
    expect(
      bad,
      'use ms- me- ps- pe- start- end- text-start text-end border-s rounded-s, margin-inline-start, inset-inline-start …',
    ).toEqual([])
  })
  it('no element with a direction of its own has a start or an end margin', () => {
    expect(ownSide('<span class="badge me-1" dir="ltr">')).toHaveLength(1)
    expect(ownSide('<code class="lg:ps-2">')).toHaveLength(1)
    expect(ownSide('<span class="me-1"><bdi dir="ltr">')).toEqual([])
    expect(
      files
        .filter((f) => f.endsWith('.vue'))
        .flatMap((f) => ownSide(readFileSync(join(src, f), 'utf8')).map((x) => `${f}: ${x}`)),
    ).toEqual([])
  })
  it('allows nothing that is gone', () => {
    for (const [file, text] of ALLOWED)
      expect(readFileSync(join(src, file), 'utf8'), `${file}: ${text}`).toContain(text)
  })
})

describe('the icons that turn round', () => {
  // style.css names them by the class the icon package writes: another name there and they silently stop turning
  const css = readFileSync(join(src, 'style.css'), 'utf8')
  const names = [...new Set([...css.matchAll(/\.lucide-([a-z0-9-]+)/g)].map((m) => m[1]!))]
  it('are in the list', () => expect(names.length).toBeGreaterThan(10))
  it.each(names)('%s carries its class', async (name) => {
    const component = name.replace(/(^|-)([a-z0-9])/g, (_, _dash, c: string) => c.toUpperCase())
    const icon = (icons as unknown as Record<string, Component>)[component]
    expect(icon, component).toBeDefined()
    const html = await renderToString(createSSRApp({ render: () => h(icon!) }))
    expect(/class="([^"]*)"/.exec(html)?.[1]?.split(' ')).toContain(`lucide-${name}`)
  })
})
