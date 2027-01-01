<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Language picker: a menu button that opens a listbox (WAI-ARIA APG). Each option is a bundled flag
// (decorative) and the language's own name, which is also its accessible name.
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, ChevronDown } from 'lucide-vue-next'
import { usePrefs } from '../stores/prefs'
import { LOCALE_FLAGS, LOCALE_NAMES, localeDir, LOCALES } from '../i18n'
import { FLAG_URLS } from '../i18n/flags'
import { listboxKey, typeahead, typeaheadMatch } from '../lib/listbox'

const props = withDefaults(
  defineProps<{
    id: string
    /** where the list opens */ placement?: 'up' | 'down'
    align?: 'start' | 'end'
    block?: boolean
  }>(),
  { placement: 'down', align: 'start', block: false },
)
const { t } = useI18n()
const prefs = usePrefs()

const open = ref(false)
const active = ref(0)
const root = ref<HTMLElement>()
const button = ref<HTMLButtonElement>()
const list = ref<HTMLElement>()
const labels = LOCALES.map((l) => [LOCALE_NAMES[l], l])
let buffer = ''
let last = 0

const selected = computed(() => LOCALES.indexOf(prefs.locale))
const optId = (i: number) => `${props.id}-opt-${i}`

async function show(i = selected.value) {
  if (!open.value) buffer = ''
  active.value = i
  open.value = true
  document.addEventListener('pointerdown', onOutside, true)
  await nextTick()
  list.value?.focus({ preventScroll: true })
  reveal()
}
function hide(refocus: boolean) {
  buffer = ''
  open.value = false
  document.removeEventListener('pointerdown', onOutside, true)
  if (refocus) button.value?.focus()
}
function onOutside(e: Event) {
  if (!root.value?.contains(e.target as Node)) hide(false)
}
function reveal() {
  void nextTick(() => document.getElementById(optId(active.value))?.scrollIntoView({ block: 'nearest' }))
}
function choose(i: number) {
  void prefs.chooseLocale(LOCALES[i]!)
  hide(true)
}
function jump(char: string) {
  const now = Date.now()
  buffer = typeahead(buffer, last, char, now)
  last = now
  const i = typeaheadMatch(labels, active.value, buffer)
  if (i >= 0) {
    active.value = i
    reveal()
  }
}

function onKey(e: KeyboardEvent) {
  const a = listboxKey(
    e.key,
    { active: active.value, count: LOCALES.length, open: open.value },
    e.ctrlKey || e.altKey || e.metaKey,
  )
  if (a.type === 'none') return
  // Tab keeps its default (focus moves on); everything else is ours. Escape must not also close a dialog around us.
  if (e.key !== 'Tab') {
    e.preventDefault()
    if (e.key === 'Escape') e.stopPropagation()
  }
  if (a.type === 'open') void show(a.active)
  else if (a.type === 'close') hide(e.key === 'Escape')
  else if (a.type === 'move') {
    active.value = a.active
    reveal()
  } else if (a.type === 'select') choose(a.active)
  else if (a.type === 'typeahead') {
    if (!open.value) {
      void show()
    }
    jump(a.char)
  }
}
function onButtonClick() {
  if (open.value) hide(true)
  else void show()
}

onBeforeUnmount(() => document.removeEventListener('pointerdown', onOutside, true))
</script>

<template>
  <div ref="root" class="relative" :class="block ? 'w-full' : 'inline-block'" :data-testid="`${id}-root`">
    <span :id="`${id}-label`" class="sr-only">{{ t('menu.language') }}</span>
    <button
      :id="id"
      ref="button"
      type="button"
      class="input flex items-center gap-2 text-start"
      :class="block ? 'w-full' : 'w-auto'"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :aria-controls="`${id}-list`"
      :aria-labelledby="`${id}-label ${id}-cur`"
      @click="onButtonClick"
      @keydown="onKey"
    >
      <img
        :src="FLAG_URLS[LOCALE_FLAGS[prefs.locale]]"
        alt=""
        aria-hidden="true"
        width="24"
        height="18"
        class="lang-flag"
      />
      <span :id="`${id}-cur`" class="min-w-0 flex-1 truncate" :lang="prefs.locale" :dir="localeDir(prefs.locale)">{{
        LOCALE_NAMES[prefs.locale]
      }}</span>
      <ChevronDown
        :size="16"
        class="flex-none text-muted transition-transform"
        :class="open ? 'rotate-180' : ''"
        aria-hidden="true"
      />
    </button>
    <ul
      v-show="open"
      :id="`${id}-list`"
      ref="list"
      role="listbox"
      tabindex="-1"
      :aria-label="t('menu.language')"
      :aria-activedescendant="open ? optId(active) : undefined"
      class="lang-list"
      :class="[placement === 'up' ? 'bottom-full mb-1' : 'top-full mt-1', align === 'end' ? 'end-0' : 'start-0']"
      @keydown="onKey"
    >
      <li
        v-for="(l, i) in LOCALES"
        :id="optId(i)"
        :key="l"
        role="option"
        :lang="l"
        :aria-selected="l === prefs.locale"
        :data-value="l"
        class="lang-opt"
        :class="{ 'lang-opt-active': i === active }"
        @click="choose(i)"
        @pointermove="active = i"
      >
        <img
          :src="FLAG_URLS[LOCALE_FLAGS[l]]"
          alt=""
          aria-hidden="true"
          width="24"
          height="18"
          class="lang-flag"
          loading="lazy"
        />
        <span class="min-w-0 flex-1" :dir="localeDir(l)">{{ LOCALE_NAMES[l] }}</span>
        <Check v-if="l === prefs.locale" :size="18" class="flex-none" aria-hidden="true" />
      </li>
    </ul>
  </div>
</template>
