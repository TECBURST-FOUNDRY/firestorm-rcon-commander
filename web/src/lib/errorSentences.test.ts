// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Every error an answer of the chat moderation routes or of the two erase routes can carry (docs/api.md, "Chat moderation"
// and "Removing a person's data") has a sentence in the interface. The table is the mapping: what the API sends -> the key
// of the sentence. A new code in the API gets a row here, or the sentence is missing.
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { ApiError, ERROR_CODES } from '../api'
import { errorMessage, i18n } from '../i18n'
import languages from '../i18n/languages.json'
import { eraseErrorMessage } from './erase'

type Via = 'plain' | 'erase'
// [routes, status, code, params, key of the sentence, which function turns it into words]
const ROWS: [string, number, string, Record<string, string>, string, Via][] = [
  // every route
  ['all', 401, 'unauthorized', {}, 'errors.unauthorized', 'plain'],
  ['all', 403, 'forbidden', {}, 'errors.forbidden', 'plain'],
  ['all', 404, 'not_found', {}, 'errors.not_found', 'plain'],
  ['all', 428, 'reauth_required', {}, 'errors.reauth_required', 'plain'],
  ['all', 429, 'too_many_requests', {}, 'errors.too_many_requests', 'plain'],
  ['all', 500, 'internal', {}, 'errors.internal', 'plain'],
  // the settings, the test, resend, discard
  ['settings', 403, 'forbidden', { reason: 'token' }, 'errors.forbidden_token', 'plain'],
  ['settings', 400, 'bad_request', { field: 'enabled' }, 'errors.bad_request', 'plain'],
  ['settings', 400, 'bad_request', { field: 'url' }, 'errors.field_url', 'plain'],
  ['settings', 400, 'bad_request', { field: 'key' }, 'errors.field_key', 'plain'],
  ['settings', 400, 'bad_request', { field: 'since' }, 'errors.field_since', 'plain'],
  ['settings', 409, 'incomplete', {}, 'errors.incomplete', 'plain'],
  ['settings', 409, 'key_needed', {}, 'errors.key_needed', 'plain'],
  ['settings', 409, 'deletions_pending', {}, 'errors.deletions_pending', 'plain'],
  ['settings', 409, 'service_in_use', {}, 'errors.service_in_use', 'plain'],
  ['settings', 503, 'internal', {}, 'errors.internal', 'plain'],
  // the list and the verdict
  ['reviews', 400, 'bad_request', { field: 'view' }, 'errors.bad_request', 'plain'],
  ['reviews', 400, 'bad_request', { field: 'limit' }, 'errors.bad_request', 'plain'],
  ['reviews', 400, 'bad_request', { field: 'offset' }, 'errors.bad_request', 'plain'],
  ['reviews', 400, 'bad_request', { field: 'verdict' }, 'errors.bad_request', 'plain'],
  ['reviews', 404, 'check_not_found', {}, 'errors.check_not_found', 'plain'],
  ['reviews', 409, 'off', {}, 'errors.off', 'plain'],
  // removing a person
  ['erase', 400, 'bad_request', { field: 'sessionId' }, 'errors.bad_request', 'erase'],
  ['erase', 400, 'bad_request', { field: 'kind' }, 'errors.bad_request', 'erase'],
  ['erase', 400, 'bad_request', { field: 'value' }, 'errors.field_value', 'erase'],
  ['erase', 400, 'bad_request', { field: 'picks' }, 'errors.field_picks', 'erase'],
  ['erase', 400, 'bad_request', { field: 'token' }, 'errors.bad_request', 'erase'],
  ['erase', 409, 'changed', {}, 'errors.changed', 'erase'],
  ['erase', 409, 'player_online', {}, 'errors.player_online', 'erase'],
  ['erase', 409, 'too_many', {}, 'errors.too_many', 'erase'],
  ['erase', 503, 'outcome_unknown', {}, 'errors.outcome_unknown', 'erase'],
  // the events of the servers are not all written yet: 503 `internal` with Retry-After, "try again in a moment"
  ['erase', 503, 'internal', {}, 'erase.busy', 'erase'],
]

const locales = Object.keys(languages)
const flat = (o: unknown, p = ''): Record<string, string> => Object.entries(o as Record<string, unknown>).reduce((a, [k, v]) => (typeof v === 'object' && v ? { ...a, ...flat(v, `${p}${k}.`) } : { ...a, [`${p}${k}`]: String(v) }), {})
const files = Object.fromEntries(locales.map((l) => [l, flat(JSON.parse(readFileSync(new URL(`../locales/${l}.json`, import.meta.url), 'utf8')))]))

describe('every error code of the chat moderation and erase routes has a sentence', () => {
  for (const [routes, status, code, params, key, via] of ROWS) {
    const what = `${routes}: ${status} ${code}${params.field ? ` {field: ${params.field}}` : params.reason ? ` {reason: ${params.reason}}` : ''}`
    it(what, () => {
      const e = new ApiError(status, code, params)
      const text = via === 'erase' ? eraseErrorMessage(e) : errorMessage(e)
      expect(text).toBe(i18n.global.t(key))
      // a sentence, not the key and not the "something went wrong" of a code nobody knew
      expect(text).not.toBe(key)
      expect(text).not.toBe(i18n.global.t('errors.unknown'))
      // and in every language
      for (const l of locales) expect(files[l]![key], `${l} ${key}`).toBeTruthy()
    })
  }
  it('has a row for every code these routes added to the API', () => {
    for (const c of ['key_needed', 'deletions_pending', 'service_in_use', 'incomplete', 'off', 'check_not_found', 'changed', 'player_online', 'too_many', 'outcome_unknown']) {
      expect(ROWS.some((r) => r[2] === c), c).toBe(true)
      expect(ERROR_CODES as readonly string[], c).toContain(c)
    }
  })
})
