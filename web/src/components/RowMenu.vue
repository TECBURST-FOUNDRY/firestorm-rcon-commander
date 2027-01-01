<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The menu of a table row: under its "..." button, and at the pointer as the context menu. Arrow keys move, Escape and Tab
// close, and the focus goes back to where it was.
import { bidiSafe } from '../i18n/bidi'
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { menuKey, menuTakes, type MenuItem } from '../lib/dataTable'
import { placeAt, type Box } from '../lib/place'

const items = ref<MenuItem[]>([])
const label = ref('')
const heading = ref('')
const el = ref<HTMLElement>()
let back: HTMLElement | null = null
const buttons = () => [...(el.value?.querySelectorAll<HTMLElement>('[role=menuitem]') ?? [])]
const parts = computed(() => items.value.map((m, i) => ({ m, i })))

/** `head`: whom it is about, as its first line. The live list may sort anew under the menu. */
async function show(list: MenuItem[], name: string, head: string, at: Box, from: HTMLElement | null) {
  hide()
  if (!list.length) return
  items.value = list
  label.value = name
  heading.value = head
  back = from
  await nextTick()
  el.value!.showPopover()
  listen(true)
  placeAt(el.value!, at, 'below')
  buttons()[menuKey('Home', 0, list)]?.focus()
}
// Not popover="auto": Linux and macOS open a context menu while the button is still down, and letting go would close it.
const away = (e: Event) => {
  if (!(e.target instanceof Node && el.value?.contains(e.target))) hide()
}
function listen(on: boolean) {
  const set = on ? window.addEventListener : window.removeEventListener
  set('pointerdown', away, true)
  set('blur', away)
  set('resize', away)
}
onBeforeUnmount(() => listen(false))
function hide() {
  listen(false)
  if (el.value?.matches(':popover-open')) el.value.hidePopover()
}
function leave() {
  hide()
  back?.focus({ preventScroll: true })
}
/** The focus goes back first: a dialog the entry opens then returns it to the row. */
function pick(m: MenuItem) {
  if (m.disabled) return
  leave()
  m.run()
}
function onKey(e: KeyboardEvent) {
  if (!menuTakes(e)) return
  if (e.key === 'Escape' || e.key === 'Tab') {
    e.preventDefault()
    e.stopPropagation()
    return leave()
  }
  const i = menuKey(e.key, buttons().indexOf(document.activeElement as HTMLElement), items.value)
  if (i >= 0) {
    e.preventDefault()
    buttons()[i]?.focus()
  }
  e.stopPropagation()
}
/** The focus went elsewhere (the palette opened): a menu without the focus is no menu. */
function onOut(e: FocusEvent) {
  if (!(e.relatedTarget instanceof Node && el.value?.contains(e.relatedTarget))) hide()
}
defineExpose({ show, hide })
</script>

<template>
  <div
    ref="el"
    popover="manual"
    class="pop menu"
    role="menu"
    :aria-label="label"
    data-testid="row-menu"
    @keydown="onKey"
    @focusout="onOut"
    @contextmenu.prevent
  >
    <p
      class="m-0 max-w-[280px] truncate px-[10px] pb-[4px] pt-[6px] font-bold"
      aria-hidden="true"
      data-testid="menu-head"
      @mousedown.prevent
      dir="auto"
    >
      {{ bidiSafe(heading) }}
    </p>
    <template v-for="{ m, i } in parts" :key="m.key">
      <hr v-if="m.apart && i" role="separator" />
      <button
        type="button"
        role="menuitem"
        tabindex="-1"
        :aria-disabled="m.disabled || undefined"
        :class="m.danger ? 'text-danger-text' : ''"
        :data-testid="`menu-${m.key}`"
        @click="pick(m)"
      >
        <component :is="m.icon" v-if="m.icon" :size="16" class="flex-none" aria-hidden="true" />{{ bidiSafe(m.label) }}
      </button>
    </template>
  </div>
</template>
