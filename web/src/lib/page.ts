// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// What a page tells the phone's shell (AppShell). The title and where "back" leads come from the route's meta; a page
// whose title is data (a server, a user) sets it here while it is shown.
import { onScopeDispose, ref, toValue, watchEffect, type MaybeRefOrGetter, type Ref } from 'vue'
import { useMedia } from './useMedia'

export const customTitle = ref('')
export const fillScreen = ref(false)
/** Desktop: the page draws its own edges and width (a server's page: its head runs from side to side). */
export const bareMain = ref(false)

/** The value belongs to the page that set it last: a page that leaves may end only after the next one is set up. */
const owners = new WeakMap<Ref, symbol>()
function whileShown<T>(target: Ref<T>, empty: T, get: () => T) {
  const me = Symbol()
  owners.set(target, me)
  watchEffect(() => {
    const v = get()
    if (owners.get(target) === me) target.value = v
  })
  onScopeDispose(() => {
    if (owners.get(target) === me) target.value = empty
  })
}

export const usePageTitle = (title: MaybeRefOrGetter<string | undefined>) =>
  whileShown(customTitle, '', () => toValue(title) ?? '')

/**
 * Chat, log and console: on a phone the page is as high as the screen and only its list scrolls, so that the input stays
 * in sight. Returns whether that is on; a screen too low for it (a phone on its side) scrolls as a normal page.
 */
export function usePageFill() {
  const on = useMedia('(max-width: 1023px) and (min-height: 520px)')
  whileShown(fillScreen, false, () => on.value)
  return on
}

export const useBareMain = (on: MaybeRefOrGetter<boolean>) => whileShown(bareMain, false, () => toValue(on))

/** Desktop: the page is as high as the window and its table scrolls in its own box. A very low window scrolls as a normal page. */
export function useTableFill() {
  const on = useMedia('(min-width: 1024px) and (min-height: 480px)')
  whileShown(fillScreen, false, () => on.value)
  return on
}
