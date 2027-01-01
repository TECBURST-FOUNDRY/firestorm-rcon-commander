<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Previous / next with "1-50 of 1,234" and, from the sm breakpoint, a page size choice.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'
import { fmtNumber } from '../lib/format'
import { PAGE_SIZES, pageCount, rangeOf } from '../lib/paging'

const props = defineProps<{
  page: number
  size: number
  total: number
  shown: number
  busy?: boolean
  idPrefix: string
  /** desktop: 32 px controls */ dense?: boolean
}>()
const emit = defineEmits<{ 'update:page': [number]; 'update:size': [number] }>()
const { t } = useI18n()
const pages = computed(() => pageCount(props.total, props.size))
/** On the desktop a button that leads nowhere is not switched off: on the last page the keyboard would lose its place. */
const go = (n: number) => {
  if (n >= 1 && n <= pages.value) emit('update:page', n)
}
const range = computed(() => rangeOf(props.page, props.size, props.total, props.shown))
</script>

<template>
  <nav class="flex flex-wrap items-center gap-2" :aria-label="t('pager.label')" :aria-busy="busy">
    <button
      type="button"
      :class="dense ? 'ctl ctl-icon' : 'btn btn-icon'"
      :disabled="!dense && (page <= 1 || busy)"
      :aria-disabled="(dense && page <= 1) || undefined"
      :aria-label="t('pager.prev')"
      data-testid="pager-prev"
      @click="go(page - 1)"
    >
      <ChevronLeft :size="20" aria-hidden="true" />
    </button>
    <p
      class="m-0 min-w-0 flex-1 text-center sm:flex-none sm:px-2"
      role="status"
      aria-live="polite"
      data-testid="pager-range"
    >
      <span class="num font-semibold">{{
        t('pager.range', { from: fmtNumber(range.from), to: fmtNumber(range.to), total: fmtNumber(total) })
      }}</span>
      <span class="num ms-2 hidden text-muted sm:inline">{{
        t('pager.page', { n: fmtNumber(page), m: fmtNumber(pages) })
      }}</span>
    </p>
    <button
      type="button"
      :class="dense ? 'ctl ctl-icon' : 'btn btn-icon'"
      :disabled="!dense && (page >= pages || busy)"
      :aria-disabled="(dense && page >= pages) || undefined"
      :aria-label="t('pager.next')"
      data-testid="pager-next"
      @click="go(page + 1)"
    >
      <ChevronRight :size="20" aria-hidden="true" />
    </button>
    <div class="ms-auto hidden items-center gap-2 sm:flex">
      <label class="text-muted" :for="`${idPrefix}-size`">{{ t('pager.size') }}</label>
      <select
        :id="`${idPrefix}-size`"
        :class="dense ? 'fld' : 'input !w-auto'"
        :value="size"
        @change="emit('update:size', Number(($event.target as HTMLSelectElement).value))"
      >
        <option v-for="n in PAGE_SIZES" :key="n" :value="n">{{ n }}</option>
      </select>
    </div>
  </nav>
</template>
