// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import { i18n } from '../i18n'
import SearchNotices from './SearchNotices.vue'

const render = (shown: number, total: number, computers: number) =>
  renderToString(createSSRApp(SearchNotices, { shown, total, computers }).use(i18n))
const VISITS = 'Showing people from the newest 1000 of 1500 matching visits.'
const NAMES = 'Other names may be missing: 201 PCs with several names match'

describe('what a player search left out', () => {
  it('says nothing when everything was read', async () => {
    expect(await render(1000, 1000, 200)).not.toContain('<p')
  })
  it('says that visits are missing', async () => {
    const html = await render(1000, 1500, 200)
    expect(html).toContain(VISITS)
    expect(html).not.toContain(NAMES)
  })
  it('says that names are missing beyond 200 computers', async () => {
    const html = await render(1000, 1000, 201)
    expect(html).toContain(NAMES)
    expect(html).not.toContain(VISITS)
  })
  it('says both', async () => {
    const html = await render(1000, 1500, 201)
    expect(html).toContain(VISITS)
    expect(html).toContain(NAMES)
  })
  // The search itself needs a browser to run: pin that it hands over the number of computers and groups its list by computer.
  it('is fed by the search', () => {
    const src = readFileSync(new URL('./PlayerSearch.vue', import.meta.url), 'utf8')
    expect(src).toContain('<SearchNotices v-if="!start" :shown="found" :total="sessionTotal" :computers="computers" />')
    expect(src).toContain('computers.value = more.total')
    expect(src).toContain("groupPeople(sessions.value ?? [], start.value ? 'computer' : 'person')")
  })
  // An entry of the start list is one PC, one of a search is a person with every linked PC: the text about a ban follows the list.
  it('says what a ban covers above the list it is true for', () => {
    const src = readFileSync(new URL('./PlayerSearch.vue', import.meta.url), 'utf8')
    for (const key of ['find.intro', 'find.sharedBan']) expect(src.split(`t('${key}')`)).toHaveLength(2) // each stands once
    expect(src).toMatch(/<p v-if="wide && !start"[^>]*>\s*\{\{ t\('find\.intro'\)/)
    // on wide and narrow screens
    expect(src).toMatch(/<template v-if="start"\s*>(?:(?!<\/template)[\s\S])*t\('find\.sharedBan'\)/)
  })
})
