// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { onUnmounted, ref } from 'vue'

export function useMedia(query: string) {
  const mq = window.matchMedia(query)
  const matches = ref(mq.matches)
  const fn = () => { matches.value = mq.matches }
  mq.addEventListener('change', fn)
  onUnmounted(() => mq.removeEventListener('change', fn))
  return matches
}

/** The desktop layout (sidebar, tables, side columns). Below it: one column, rows and sheets. Same width as Tailwind's `lg:`. */
export const useWide = () => useMedia('(min-width: 1024px)')

/** Room for the two widest tables (servers, players) beside the sidebar, in every language. Between `useWide` and this: rows, so that no column or button is cut off. */
export const useTableRoom = () => useMedia('(min-width: 1240px)')

/** Room for the sidebar with its texts; below it is a rail of icons. */
export const useSidebarRoom = () => useMedia('(min-width: 1280px)')
