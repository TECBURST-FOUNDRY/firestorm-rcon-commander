<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts" generic="T, K extends string">
// A desktop page that is one table: search, filters or the bar for the selected rows, the table, the open row beside it,
// the pages. What the rows are, what they are called and what can be done with them is the page's business.
import { computed, ref, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { PanelRight, Search, X } from 'lucide-vue-next'
import { nameShown } from '../i18n/bidi'
import DataTable from './DataTable.vue'
import DetailPane from './DetailPane.vue'
import Pager from './Pager.vue'
import type { Column, MenuItem, Selection, Sort } from '../lib/dataTable'
import { topDialog } from '../lib/openDialogs'
import { useTableFill } from '../lib/page'
import { useCommands } from '../lib/shortcuts'
import { useOpenRow, type Entry, type Write } from '../lib/tableState'

const props = defineProps<{
  /** prefix of the ids in the page */
  id: string
  label: string
  searchLabel: string
  /** the rows in the order they are shown; null while the first ones load */
  entries: readonly Entry<T>[] | null
  /** all rows known, for the open one: a filter may hide it from the table */
  known?: readonly Entry<T>[]
  /** the name of a row as it may be read out and shown (masked, if it is free text) */
  nameOf: (x: T) => string
  columns: readonly Column<K>[]
  sort?: Sort<K>
  /** what can be done with a row, after "Details" */
  menu?: (x: T) => MenuItem[]
  selection?: Selection
  /** how many rows the bar for the selected ones speaks of */
  chosen?: number
  empty: string
  error?: string
  /** other rows are on their way */
  busy?: boolean
  /** the rows are not what the search and filters ask for (usePagedList) */
  stale?: boolean
  paging?: { page: number; size: number; total: number }
  /** keeps the memory of the tab apart from the other tables' */
  scope: string
  form: RegExp
  /** what the open row is called in the address, when it is not `open` */
  openAs?: string
  /** goes to the page a row is on, when the page itself cuts the list */
  toPage?: (id: string) => void
  /** what the details say when the open row is not there any more */
  gone?: string
  /** the bar never needs a second line: 36 px, its search 240 px wide */
  oneLine?: boolean
  write: Write
  rowClass?: (x: T) => string
}>()
const q = defineModel<string>('q', { required: true })
const emit = defineEmits<{
  search: []
  sort: [K]
  'update:selection': [Selection]
  clear: []
  retry: []
  page: [number]
  size: [number]
}>()
defineSlots<{
  filters?(): unknown
  bulk?(): unknown
  cell(p: { row: T; col: K; width: number }): unknown
  action?(p: { row: T; width: number }): unknown
  pane(p: { row: T }): unknown
  note?(): unknown
}>()

const { t } = useI18n()
const fill = useTableFill()
const table = ref<{ focusRow: (key?: string | null) => void; showRow: (key: string) => void; toTop: () => void }>()
const pane = ref<InstanceType<typeof DetailPane>>()
const search = ref<HTMLInputElement>()
const shown = computed(() => props.entries ?? [])
const all = computed(() => props.known ?? shown.value)
const byId = computed(() => new Map(all.value.map((e) => [e.id, e])))
const { openId, opened, name, open, close } = useOpenRow<T>({
  scope: toRef(() => props.scope),
  entries: all,
  shown,
  toPage: props.toPage,
  key: props.openAs,
  form: props.form,
  write: props.write,
  table,
  pane,
})
const paneTitle = computed(() =>
  opened.value
    ? props.nameOf(opened.value.of)
    : name.value !== undefined
      ? nameShown(name.value, `#${openId.value}`)
      : t('players.details'),
)
watch(
  () => props.paging?.page,
  () => table.value?.toTop(),
)

const menuOf = (e: Entry<T>): MenuItem[] => [
  { key: 'details', label: t('players.details'), icon: PanelRight, run: () => open(e, true) },
  ...props.menu!(e.of).map((m, i) => (i ? m : { ...m, apart: true })),
]
/** Escape: the details first, then the selection. */
function onEsc(e: KeyboardEvent) {
  if (e.defaultPrevented || (e.target as HTMLElement).closest('input[type=search], [popover]')) return
  if (openId.value) {
    e.preventDefault()
    close()
  } else if (props.selection?.ids.size) {
    e.preventDefault()
    emit('clear')
  }
}
/** What had the focus is gone (a button with its row, a bar with its selection): the keyboard goes on in the details, the table or the search. */
const refocus = () =>
  setTimeout(() => {
    if (document.activeElement !== document.body || topDialog()) return
    if (pane.value) pane.value.focus()
    else if (shown.value.length) table.value?.focusRow()
    else if (props.entries) search.value?.focus()
  }, 50)
watch(opened, (e, was) => {
  if (was && !e && openId.value) refocus()
})
watch(
  () => props.entries?.length,
  (n, was) => {
    if (n === 0 && was && document.activeElement !== document.body /* nothing had it */) refocus()
  },
)
function clear() {
  emit('clear')
  table.value?.focusRow()
}
defineExpose({ refocus })

useCommands(() => [
  {
    id: 'search',
    group: 'actions',
    label: props.searchLabel,
    icon: Search,
    keys: '/',
    run: () => search.value?.focus(),
  },
])
</script>

<template>
  <section
    class="px-4 pb-[8px] text-[14px]"
    :class="fill ? 'flex min-h-0 flex-auto flex-col' : ''"
    :aria-label="label"
    @keydown.esc="onEsc"
  >
    <div
      class="flex flex-none items-center gap-x-[8px]"
      :class="oneLine ? 'h-[36px]' : 'min-h-[36px] flex-wrap gap-y-[2px] pb-[4px]'"
      data-testid="toolbar"
    >
      <div class="relative flex-none" :class="oneLine ? 'w-[240px]' : 'w-[clamp(200px,20vw,300px)]'">
        <Search :size="16" class="pointer-events-none absolute start-[10px] top-[8px] text-muted" aria-hidden="true" />
        <label class="sr-only" :for="`${id}-q`">{{ searchLabel }}</label>
        <input
          :id="`${id}-q`"
          ref="search"
          v-model="q"
          type="search"
          class="fld w-full !ps-[32px]"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          :placeholder="searchLabel"
          @input="emit('search')"
        />
      </div>
      <div
        v-if="chosen"
        class="flex min-w-0 flex-1 items-center gap-[8px]"
        role="group"
        :aria-label="t('bulk.selected', { n: chosen })"
        data-testid="bulk-bar"
      >
        <span class="num flex-none font-semibold" role="status">{{ t('bulk.selected', { n: chosen }) }}</span>
        <slot name="bulk" />
        <button type="button" class="ctl ctl-ghost ms-auto" data-testid="bulk-clear" @click="clear">
          <X :size="16" aria-hidden="true" />{{ t('bulk.clear') }}
        </button>
      </div>
      <slot v-else name="filters" />
    </div>
    <p v-if="error" class="m-0 flex flex-none items-center gap-[8px] pb-[6px] text-danger-text" role="alert">
      {{ error }}<button type="button" class="ctl" @click="emit('retry')">{{ t('common.retry') }}</button>
    </p>

    <div class="flex items-stretch gap-[12px]" :class="fill ? 'min-h-0 flex-auto' : ''">
      <p
        v-if="entries && !entries.length"
        class="m-0 min-w-0 flex-1 self-start rounded-lg border border-border bg-surface p-8 text-center text-muted"
        role="status"
        data-testid="list-empty"
      >
        {{ empty }}
      </p>
      <DataTable
        v-else-if="entries || !error"
        ref="table"
        class="max-h-full min-w-0 flex-1 self-start"
        :label="label"
        :rows="shown"
        :columns="columns"
        :row-key="(e: Entry<T>) => e.id"
        :row-name="(e: Entry<T>) => nameOf(e.of)"
        :row-class="rowClass ? (e: Entry<T>) => rowClass!(e.of) : undefined"
        :sort="sort"
        :selection="selection"
        :open-key="opened?.id"
        :menu="menu ? menuOf : undefined"
        :loading="!entries"
        :busy="busy"
        :stale="stale"
        @sort="emit('sort', $event)"
        @update:selection="emit('update:selection', $event)"
        @open="
          (key, focus) => {
            const e = byId.get(key)
            if (e) open(e, focus)
          }
        "
      >
        <template #cell="{ row, col, width }"><slot name="cell" :row="row.of" :col="col" :width="width" /></template>
        <template v-if="$slots.action" #action="{ row, width }"
          ><slot name="action" :row="row.of" :width="width"
        /></template>
      </DataTable>
      <DetailPane v-if="openId && entries" ref="pane" :title="paneTitle" @close="close">
        <slot v-if="opened" name="pane" :row="opened.of" />
        <p v-else class="m-0 text-muted" role="status" data-testid="entry-gone">{{ gone ?? t('table.gone') }}</p>
      </DetailPane>
    </div>

    <div class="flex flex-none flex-wrap items-center gap-x-[16px] gap-y-[4px] pt-[8px] empty:hidden">
      <slot name="note" />
      <Pager
        v-if="paging && entries?.length"
        class="flex-[1_0_520px]"
        :page="paging.page"
        :size="paging.size"
        :total="paging.total"
        :shown="entries.length"
        :busy="busy"
        :id-prefix="id"
        dense
        @update:page="emit('page', $event)"
        @update:size="emit('size', $event)"
      />
    </div>
  </section>
</template>
