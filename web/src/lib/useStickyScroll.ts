// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { nextTick, ref, watch, type Ref, type WatchSource } from 'vue'

/** Keeps a scroll box pinned to the bottom while the user is at the bottom. */
export function useStickyScroll(el: Ref<HTMLElement | undefined>, source: WatchSource, paused?: Ref<boolean>) {
  const atBottom = ref(true)
  const onScroll = () => {
    const e = el.value
    if (e) atBottom.value = e.scrollHeight - e.scrollTop - e.clientHeight < 40
  }
  const toBottom = () => {
    const e = el.value
    if (e) {
      e.scrollTop = e.scrollHeight
      atBottom.value = true
    }
  }
  watch(
    source,
    async () => {
      if (paused?.value || !atBottom.value) return
      await nextTick()
      toBottom()
    },
    { flush: 'post' },
  )
  return { atBottom, onScroll, toBottom }
}
