// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { reactive } from 'vue'
import { ApiError } from '../api'

export type ReauthMethod = 'password' | 'second' | 'provider'

/**
 * Sensitive changes need a fresh check: a second factor, the password when none is enrolled, or the provider login
 * again for a provider account. The server answers 428 reauth_required with the method; the view runs `guarded`,
 * which asks through the ReauthDialog and repeats the call. (The provider login leaves the page: the server sends the
 * browser back with ?reauth=ok or ?reauth=error, see `reauthResult`.)
 */
export function useReauth() {
  const state = reactive<{
    open: boolean
    method: ReauthMethod
    provider: string
    resolve: ((ok: boolean) => void) | null
  }>({ open: false, method: 'password', provider: '', resolve: null })
  const ask = (method: ReauthMethod, provider = '') =>
    new Promise<boolean>((resolve) => {
      state.method = method
      state.provider = provider
      state.resolve = resolve
      state.open = true
    })
  async function guarded<T>(fn: () => Promise<T>): Promise<T | undefined> {
    try {
      return await fn()
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 428) throw e
      const m = e.params.method
      if (!(await ask(m === 'second' || m === 'provider' ? m : 'password', e.params.provider ?? ''))) return undefined
      return await fn()
    }
  }
  const done = (ok: boolean) => {
    state.open = false
    state.resolve?.(ok)
    state.resolve = null
  }
  return { state, guarded, done }
}

/** The result a provider reauth left in the query of the page it came back to (and removes it from the address). */
export function reauthResult(): 'ok' | 'error' | '' {
  const u = new URL(location.href)
  const v = u.searchParams.get('reauth')
  if (v !== 'ok' && v !== 'error') return ''
  u.searchParams.delete('reauth')
  history.replaceState(history.state, '', u.pathname + u.search + u.hash)
  return v
}
