// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from './transport'
import { createHttpTransport, onUnauthorized, WRITE_HEADER } from './http'
import { errorMessage } from '../i18n'

const json = (status: number, body?: unknown) =>
  new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

function setup(res: Response | (() => Promise<Response>)) {
  const fn = vi.fn(async () => (typeof res === 'function' ? res() : res))
  return { fn, t: createHttpTransport(fn as unknown as typeof fetch) }
}
const headersOf = (fn: ReturnType<typeof vi.fn>) =>
  (fn.mock.calls[0] as unknown as [string, RequestInit])[1].headers as Record<string, string>

afterEach(() => onUnauthorized(() => {}))

describe('http transport', () => {
  it('sends X-Panel on every write and not on reads', async () => {
    for (const method of ['POST', 'PATCH', 'DELETE'] as const) {
      const { fn, t } = setup(json(204))
      await t.request(method, '/x', method === 'DELETE' ? undefined : { a: 1 })
      expect(headersOf(fn)[WRITE_HEADER]).toBe('1')
    }
    const { fn, t } = setup(json(200, { ok: true }))
    await t.request('GET', '/health')
    expect(headersOf(fn)[WRITE_HEADER]).toBeUndefined()
  })

  it('prefixes /api, sends JSON and returns undefined on 204', async () => {
    const { fn, t } = setup(json(204))
    expect(await t.request('POST', '/auth/login', { password: 'p' })).toBeUndefined()
    const [url, init] = fn.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/auth/login')
    expect(init.body).toBe('{"password":"p"}')
  })

  it('turns the error body into ApiError with code and params', async () => {
    const { t } = setup(json(502, { error: { code: 'rcon_error', params: { message: 'nope' } } }))
    const e = await t.request('POST', '/servers/a/console', { command: 'x' }).catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e).toMatchObject({ status: 502, code: 'rcon_error', params: { message: 'nope' } })
  })

  it('keeps the whole error body (config_invalid carries `problems` next to `error`)', async () => {
    const problems = [{ line: 3, column: 5, code: 'x', message: 'bad' }]
    const { t } = setup(json(422, { error: { code: 'config_invalid' }, problems }))
    const e = await t.request('PUT', '/config', { content: 'x' }).catch((x) => x)
    expect(e).toMatchObject({ status: 422, code: 'config_invalid', body: { problems } })
  })

  it('maps non-JSON errors to unknown and network failures to network', async () => {
    const a = await setup(new Response('<html>', { status: 500 }))
      .t.request('GET', '/servers')
      .catch((x) => x)
    expect(a).toMatchObject({ status: 500, code: 'unknown' })
    const b = await setup(() => Promise.reject(new TypeError('fetch failed')))
      .t.request('GET', '/servers')
      .catch((x) => x)
    expect(b).toMatchObject({ status: 0, code: 'network' })
  })

  it('notifies on 401 except for the login call', async () => {
    const seen = vi.fn()
    onUnauthorized(seen)
    await setup(json(401, { error: { code: 'unauthorized' } }))
      .t.request('GET', '/servers')
      .catch(() => {})
    expect(seen).toHaveBeenCalledTimes(1)
    await setup(json(401, { error: { code: 'invalid_password' } }))
      .t.request('POST', '/auth/login', { password: 'x' })
      .catch(() => {})
    expect(seen).toHaveBeenCalledTimes(1)
  })
})

describe('errorMessage', () => {
  it('translates known codes with params', () => {
    expect(errorMessage(new ApiError(400, 'rcon_error', { message: 'boom' }))).toContain('boom')
    expect(errorMessage(new ApiError(401, 'invalid_password'))).not.toContain('invalid_password')
  })
  it('falls back for unknown codes and non-API errors', () => {
    const generic = errorMessage(new ApiError(500, 'unknown'))
    expect(errorMessage(new ApiError(418, 'some_new_code'))).toBe(generic)
    expect(errorMessage(new Error('x'))).toBe(generic)
  })
})

describe('writing', () => {
  it('is true while a change runs and until its answer has reached the page, not for reads', async () => {
    vi.resetModules() // the count is the module's: changes of the tests above may still settle
    const { createHttpTransport, writing, WRITE_SETTLE_MS } = await import('./http')
    vi.useFakeTimers()
    try {
      let done!: (r: Response) => void
      const t = createHttpTransport(
        (() =>
          new Promise<Response>((r) => {
            done = r
          })) as unknown as typeof fetch,
      )
      const read = t.request('GET', '/x')
      expect(writing()).toBe(false)
      done(new Response('{}'))
      await read
      const write = t.request('POST', '/x', {})
      expect(writing()).toBe(true)
      done(new Response('{}'))
      await write
      expect(writing()).toBe(true)
      vi.advanceTimersByTime(WRITE_SETTLE_MS)
      expect(writing()).toBe(false)
      const bad = t.request('POST', '/x', {}).catch(() => 'no')
      done(new Response('{}', { status: 500 }))
      expect(await bad).toBe('no')
      vi.advanceTimersByTime(WRITE_SETTLE_MS)
      expect(writing()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })
})
