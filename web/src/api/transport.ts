// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import type { ErrorCode } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly code: ErrorCode | 'network' | 'unknown' | (string & {})
  readonly params: Record<string, string>
  /** the whole error body, for answers that carry more than a code (config_invalid: `problems`) */
  readonly body?: unknown
  constructor(status: number, code: string, params: Record<string, string> = {}, body?: unknown) {
    super(code)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.params = params
    this.body = body
  }
}

export type Method = 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'

export interface StreamHandle {
  close(): void
}
export type StreamStatus = 'connecting' | 'open' | 'reconnecting'

export interface StreamOptions {
  /** event name -> handler receiving the parsed JSON payload */
  on: Record<string, (data: unknown) => void>
  onStatus?: (s: StreamStatus) => void
  /** called before each (re)connect; may return a path with a resume cursor */
  resolvePath?: () => string
  /** awaited after a failed connection, before the next try (it may change what `resolvePath` returns) */
  beforeRetry?: () => Promise<void>
}

/** One page of a list plus the number of all matches (X-Total-Count). */
export interface Paged<T> {
  items: T[]
  total: number
}

export interface Transport {
  request<T>(method: Method, path: string, body?: unknown): Promise<T>
  /** GET a paged list endpoint: the array body and the X-Total-Count header. */
  requestPaged<T>(path: string): Promise<Paged<T>>
  stream(path: string, opts: StreamOptions): StreamHandle
}
