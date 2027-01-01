// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import {
  computed,
  inject,
  onUnmounted,
  provide,
  ref,
  shallowRef,
  watch,
  type ComputedRef,
  type InjectionKey,
  type Ref,
  type ShallowRef,
} from 'vue'
import { api, ApiError, type LogLine, type ServerDetail, type ServerSummary } from '../api'
import type { StreamStatus } from '../api'
import { useFleet } from '../stores/fleet'

export interface ServerContext {
  id: Ref<string>
  detail: ShallowRef<ServerDetail | null>
  summary: ComputedRef<ServerSummary | null>
  error: Ref<unknown>
  reload: () => Promise<void>
  lines: ShallowRef<LogLine[]>
  logStatus: ComputedRef<StreamStatus>
}
const KEY: InjectionKey<ServerContext> = Symbol('server')
export const MAX_LINES = 2000

export function provideServer(id: Ref<string>): ServerContext {
  const fleet = useFleet()
  const detail = shallowRef<ServerDetail | null>(null)
  const error = ref<unknown>(null)
  const lines = shallowRef<LogLine[]>([])
  const logStatus = computed(() => fleet.status)
  let unwatch: (() => void) | null = null
  let buf: LogLine[] = []
  let flushT: ReturnType<typeof setTimeout> | undefined

  // a server that was deleted is not "online" any more, whatever its last detail said
  const gone = ref(false)
  const summary = computed(() => (gone.value ? null : (fleet.all.find((s) => s.id === id.value) ?? detail.value)))
  // counts the details the stream pushed: an answer to a request that began before the last one is older, it is dropped
  let pushed = 0

  async function reload() {
    const mine = id.value
    const before = pushed
    try {
      const d = await api.server(mine)
      if (mine === id.value && before === pushed) {
        detail.value = d
        error.value = null
      }
    } catch (e) {
      if (mine === id.value) error.value = e
    }
  }
  // batch log lines: one render per 150 ms however fast they arrive
  const flush = () => {
    flushT = undefined
    const next = lines.value.concat(buf)
    buf = []
    lines.value = next.length > MAX_LINES ? next.slice(-MAX_LINES) : next
  }
  function open() {
    detail.value = null
    error.value = null
    lines.value = []
    buf = []
    gone.value = false
    void reload()
    // pushed by the server (SSE) whenever players, game state or config change
    // the tab's one stream (fleet store) carries this server's detail and log too
    unwatch = fleet.watch({
      id: id.value,
      onDetail: (d) => {
        pushed++
        detail.value = d
        error.value = null
      },
      onLine: (l) => {
        buf.push(l)
        flushT ??= setTimeout(flush, 150)
      },
      // the numbering started again (the instance was replaced or the panel restarted): what is shown is of an earlier run
      onReset: () => {
        clearTimeout(flushT)
        flushT = undefined
        buf = []
        lines.value = []
      },
      onGone: () => {
        gone.value = true
        detail.value = null
        error.value = new ApiError(404, 'not_found')
      },
    })
  }
  function close() {
    unwatch?.()
    unwatch = null
    clearTimeout(flushT)
    flushT = undefined
  }
  // switching servers: the new watch replaces the old one, so the stream reconnects once
  watch(
    id,
    () => {
      clearTimeout(flushT)
      flushT = undefined
      open()
    },
    { immediate: true },
  )
  onUnmounted(close)

  const ctx: ServerContext = { id, detail, summary, error, reload, lines, logStatus }
  provide(KEY, ctx)
  return ctx
}

export function useServer(): ServerContext {
  const c = inject(KEY)
  if (!c) throw new Error('useServer outside ServerView')
  return c
}
