// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { computed, shallowRef, ref, triggerRef } from 'vue'
import { api, streamEvents } from '../api'
import type { EventsHandle, LogLine, ServerDetail, ServerSummary, StreamStatus } from '../api'

/** Who gets the selected server's pushed detail and log lines. */
export interface Focus {
  id: string
  onDetail: (d: ServerDetail) => void
  onLine: (l: LogLine) => void
  /** the numbering of the log started again: clear the lines */
  onReset?: () => void
  /** the server was deleted (the fleet said so, or a reconnect met 404) */
  onGone?: () => void
}

/** A tab that stays hidden this long gives its connection back (a browser allows 6 per host on plain HTTP). */
export const HIDDEN_CLOSE_MS = 2000
/** A page that was away longer than this opens its stream again when it returns: a sleeping phone drops it silently. */
export const AWAY_RECONNECT_MS = 5000

export const useFleet = defineStore('fleet', () => {
  const map = shallowRef(new Map<string, ServerSummary>())
  const loaded = ref(false)
  const status = ref<StreamStatus>('connecting')
  let handle: EventsHandle | null = null
  let focus: Focus | null = null
  let flush: ReturnType<typeof setTimeout> | undefined
  let hideTimer: ReturnType<typeof setTimeout> | undefined
  let hiddenAt = 0
  let suspended = false
  // When the stream last said something about a server. An answer to a request that began before that is older than
  // the stream and must not overwrite it (`mark`, `upsert`).
  let clock = 0
  const stamp = new Map<string, number>()

  // events can arrive in bursts (130 servers); coalesce into one render per 200 ms
  const schedule = () => {
    if (flush) return
    flush = setTimeout(() => {
      flush = undefined
      triggerRef(map)
    }, 200)
  }

  const all = computed(() => [...map.value.values()])
  const totals = computed(() => {
    let online = 0,
      players = 0,
      outdated = 0
    for (const s of map.value.values()) {
      if (s.state === 'online') {
        online++
        players += s.players
      }
      if (s.updateAvailable) outdated++
    }
    return { servers: map.value.size, online, players, outdated }
  })
  const tags = computed(() => [...new Set(all.value.flatMap((s) => s.tags))].sort())

  const hidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden'
  /**
   * A page the person cannot see holds no stream: hidden for HIDDEN_CLOSE_MS it closes it, and when it is shown again
   * the stream opens anew (the list, the open server and the log after the last line come fresh). Also after a long
   * time away without the stop (a phone that slept).
   */
  function onVisibility() {
    if (!handle) return
    if (hidden()) {
      if (!hiddenAt) hiddenAt = Date.now()
      clearTimeout(hideTimer)
      hideTimer = setTimeout(() => {
        suspended = true
        handle?.suspend()
      }, HIDDEN_CLOSE_MS)
      return
    }
    clearTimeout(hideTimer)
    const away = hiddenAt ? Date.now() - hiddenAt : 0
    hiddenAt = 0
    if (suspended || away > AWAY_RECONNECT_MS) {
      suspended = false
      status.value = 'connecting'
      handle.resume()
    }
  }

  function start() {
    if (handle) return
    handle = streamEvents(
      {
        onList: (list) => {
          clock++
          for (const s of list) stamp.set(s.id, clock)
          map.value = new Map(list.map((s) => [s.id, s]))
          loaded.value = true
          triggerRef(map)
        },
        onServer: (s) => {
          stamp.set(s.id, ++clock)
          map.value.set(s.id, s)
          schedule()
        },
        onRemoved: (id) => {
          stamp.set(id, ++clock)
          map.value.delete(id)
          schedule()
          if (focus?.id === id) focus.onGone?.()
        },
        onDetail: (d) => {
          if (focus && d.id === focus.id) {
            stamp.set(d.id, ++clock)
            focus.onDetail(d)
          }
        },
        onLine: (l) => {
          focus?.onLine(l)
        },
        onReset: () => {
          focus?.onReset?.()
        },
        onGone: (id) => {
          map.value.delete(id)
          schedule()
          if (focus?.id === id) focus.onGone?.()
        },
        onStatus: (s) => {
          status.value = s
        },
      },
      focus?.id ?? null,
    )
    suspended = false
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibility)
      if (hidden()) onVisibility() // opened in the background: no connection kept for it
    }
  }
  /**
   * Also stream this server's detail and log over the tab's one stream
   * (reconnects with the new server). Returns the function that ends it.
   */
  function watch(f: Focus): () => void {
    focus = f
    handle?.setServer(f.id)
    return () => {
      if (focus === f) {
        focus = null
        handle?.setServer(null)
      }
    }
  }
  function stop() {
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibility)
    clearTimeout(hideTimer)
    hiddenAt = 0
    suspended = false
    handle?.close()
    handle = null
    loaded.value = false
    map.value = new Map()
    stamp.clear()
  }
  /** The moment to remember before a request: pass it to `upsert` with the answer. */
  const mark = () => clock
  /**
   * Put a locally known fresh summary in (after create/update/runtime). With the `mark` taken before the request: an
   * answer the stream has overtaken (it said something about this server since) is older, and is dropped.
   */
  function upsert(s: ServerSummary, since?: number) {
    if (since !== undefined && (stamp.get(s.id) ?? 0) > since) return
    map.value.set(s.id, s)
    triggerRef(map)
  }
  function remove(id: string) {
    map.value.delete(id)
    triggerRef(map)
  }
  async function refresh() {
    const l = await api.servers()
    map.value = new Map(l.map((s) => [s.id, s]))
    loaded.value = true
    triggerRef(map)
  }

  return {
    all,
    totals,
    tags,
    loaded,
    status,
    start,
    stop,
    watch,
    mark,
    upsert,
    remove,
    refresh,
    byId: (id: string) => map.value.get(id),
  }
})
