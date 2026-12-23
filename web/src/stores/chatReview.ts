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
  /** counts up with every decision, so that an answer to an earlier question can be told from a current one */
  const generation = ref(0)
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
  /**
   * A page that counted them itself (the list answers with `open` too). `since` is `generation` as it was when the request
   * started: a count that was asked for before a decision is older than the decision and is dropped.
   */
  function set(n: number, since = generation.value) { if (since === generation.value) open.value = n }
  function clear() { open.value = null }
  /**
   * A message got its verdict (`wasOpen`: it was one of the flagged ones nobody had decided on): the number goes down at once, in the tab of the page and in the menu alike (they
   * both show `open`), and every count that was asked for earlier is dropped. The next answer of the server confirms it.
   */
  function decided(wasOpen: boolean) {
    generation.value++
    run++
    if (wasOpen && open.value) open.value--
    void refresh()
  }
  return { open, generation, refresh, start, stop, set, clear, decided }
})
