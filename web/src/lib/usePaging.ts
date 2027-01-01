// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Page and page size of a list: the page lives in the URL (?page=) so back/forward and links work.
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { DEFAULT_PAGE_SIZE, parsePage, parsePageSize } from './paging'

const SIZE_KEY = 'panel.pageSize'
const stored = (() => {
  try {
    return localStorage.getItem(SIZE_KEY)
  } catch {
    return null
  }
})()
// shared by every list, remembered in this browser
const pageSize = ref(stored ? parsePageSize(stored) : DEFAULT_PAGE_SIZE)
watch(pageSize, (v) => {
  try {
    localStorage.setItem(SIZE_KEY, String(v))
  } catch {
    /* private mode */
  }
})

export function usePaging() {
  const route = useRoute()
  const router = useRouter()
  const page = computed(() => parsePage(route.query.page))
  /** `replace`: the correction of a bad page must not add a history entry. */
  function setPage(p: number, replace = false) {
    const query = { ...route.query }
    if (p <= 1) delete query.page
    else query.page = String(p)
    return (replace ? router.replace : router.push)({ query })
  }
  function setSize(n: number) {
    pageSize.value = parsePageSize(n)
    return setPage(1, true)
  }
  return { page, size: pageSize, setPage, setSize }
}
