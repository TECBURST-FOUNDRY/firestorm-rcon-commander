// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { ApiError, type Method, type Paged, type StreamHandle, type StreamOptions, type Transport } from './transport'

/** Header every write must carry (docs/api.md). */
export const WRITE_HEADER = 'X-Panel'

let unauthorizedHandler: (() => void) | null = null
export function onUnauthorized(fn: () => void) {
  unauthorizedHandler = fn
}
export function notifyUnauthorized() {
  unauthorizedHandler?.()
}

let writes = 0
/** Is a change on its way? Its answer may hold something that is shown only once (a token, recovery codes), so the page must not be loaded anew. */
export const writing = () => writes > 0
/** The answer still has to reach the page (a dialog opens): the change counts as running a moment longer. */
export const WRITE_SETTLE_MS = 200

export function createHttpTransport(fetchImpl: typeof fetch = (...a) => fetch(...a)): Transport {
  async function raw(method: Method, path: string, body?: unknown): Promise<{ res: Response; data: unknown }> {
    if (method === 'GET') return send(method, path, body)
    writes++
    try {
      return await send(method, path, body)
    } finally {
      setTimeout(() => {
        writes--
      }, WRITE_SETTLE_MS)
    }
  }
  async function send(method: Method, path: string, body?: unknown): Promise<{ res: Response; data: unknown }> {
    const headers: Record<string, string> = { Accept: 'application/json' }
    if (method !== 'GET') headers[WRITE_HEADER] = '1'
    let payload: string | undefined
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json'
      payload = JSON.stringify(body)
    }
    let res: Response
    try {
      res = await fetchImpl(`/api${path}`, { method, headers, body: payload, credentials: 'same-origin' })
    } catch {
      throw new ApiError(0, 'network')
    }
    if (res.ok) {
      if (res.status === 204) return { res, data: undefined }
      const text = await res.text()
      return { res, data: text ? JSON.parse(text) : undefined }
    }
    let code = 'unknown'
    let params: Record<string, string> = {}
    let errBody: unknown
    try {
      const j = (await res.json()) as { error?: { code?: string; params?: Record<string, string> } }
      errBody = j
      if (j.error?.code) code = j.error.code
      if (j.error?.params) params = j.error.params
    } catch {
      /* body was not our error shape */
    }
    // only a refused session ends the session in the UI: a wrong code or password also answers 401
    if (res.status === 401 && code === 'unauthorized') unauthorizedHandler?.()
    throw new ApiError(res.status, code, params, errBody)
  }

  async function request<T>(method: Method, path: string, body?: unknown): Promise<T> {
    return (await raw(method, path, body)).data as T
  }

  async function requestPaged<T>(path: string): Promise<Paged<T>> {
    const { res, data } = await raw('GET', path)
    const items = (Array.isArray(data) ? data : []) as T[]
    const n = Number(res.headers.get('X-Total-Count'))
    return { items, total: Number.isFinite(n) && res.headers.has('X-Total-Count') ? n : items.length }
  }

  function stream(path: string, opts: StreamOptions): StreamHandle {
    let es: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    let closed = false
    let attempt = 0

    const connect = () => {
      if (closed) return
      opts.onStatus?.(attempt === 0 ? 'connecting' : 'reconnecting')
      es = new EventSource(`/api${opts.resolvePath ? opts.resolvePath() : path}`)
      es.onopen = () => {
        attempt = 0
        opts.onStatus?.('open')
      }
      for (const [name, fn] of Object.entries(opts.on)) {
        es.addEventListener(name, (ev) => {
          try {
            fn(JSON.parse((ev as MessageEvent<string>).data))
          } catch {
            /* ignore malformed event */
          }
        })
      }
      es.onerror = () => {
        es?.close()
        es = null
        if (closed) return
        opts.onStatus?.('reconnecting')
        // EventSource hides the status code; probe auth so an expired session ends the loop.
        void fetchImpl('/api/auth/me', { credentials: 'same-origin' })
          .then((r) => {
            if (r.status === 401) unauthorizedHandler?.()
          })
          .catch(() => {})
        const delay = Math.min(15000, 500 * 2 ** attempt) + Math.random() * 300
        attempt++
        void (opts.beforeRetry?.() ?? Promise.resolve())
          .catch(() => {})
          .then(() => {
            if (!closed) timer = setTimeout(connect, delay)
          })
      }
    }
    connect()
    return {
      close() {
        closed = true
        clearTimeout(timer)
        es?.close()
      },
    }
  }

  return { request, requestPaged, stream }
}
