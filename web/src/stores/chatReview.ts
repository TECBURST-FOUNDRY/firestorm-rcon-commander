// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api } from '../api'
import { useAuth } from './auth'
import { POLL_MS } from '../lib/chatReview'

/** Does the account get the chat moderation page: the feature has a page for it and it may review somewhere. */
export const useModerationAccess = () => {
  const auth = useAuth()
  return computed(() => !!auth.me?.chatModeration && auth.canAny('chat.review'))
}

/**
 * The number of messages that wait for a decision (the badge in the menu). It is asked for calmly: about once a minute,
 * only while the page is visible, once more when the page comes back and after each decision. It is never the list.
 */
export const useChatReview = defineStore('chatReview', () => {
  const open = ref<number | null>(null)
  const access = useModerationAccess()
  let timer: ReturnType<typeof setInterval> | undefined
  let run = 0

  async function refresh() {
    if (!access.value) { open.value = null; return }
    const mine = ++run
    try {
      const r = await api.chatReviews({ view: 'open', limit: 1 })
      if (mine === run && access.value) open.value = r.open
    } catch { /* the badge stays as it was; the page itself shows errors */ }
  }
  const visible = () => typeof document === 'undefined' || document.visibilityState === 'visible'
  const tick = () => { if (visible()) void refresh() }
  const onVisible = () => { if (visible()) void refresh() }
  function start() {
    stop()
    void refresh()
    timer = setInterval(tick, POLL_MS)
    document.addEventListener('visibilitychange', onVisible)
  }
  function stop() {
    clearInterval(timer); timer = undefined
    document.removeEventListener('visibilitychange', onVisible)
    run++
  }
  /** a page that counted them itself (the list answers with `open` too) */
  function set(n: number) { open.value = n }
  function clear() { open.value = null }
  return { open, refresh, start, stop, set, clear }
})
