<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts" generic="T, K extends string">
// The table of the desktop: sorted by its heads, rows selected with the checkbox, Space, Shift and Ctrl, opened by a click
// or Enter, with one menu per row that is the context menu too. It fills its box and scrolls in it, the head stays. The
// rules are in lib/dataTable.ts; what the rows are and what is done with them is the page's business.
import { computed, nextTick, onBeforeUnmount, onBeforeUpdate, onMounted, onUpdated, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowDown, ArrowUp, MoreHorizontal } from 'lucide-vue-next'
import RowMenu from './RowMenu.vue'
import {
  allState,
  ariaSort,
  rangeTo,
  rowAfterChange,
  tableKey,
  toggleAll,
  toggleRow,
  visibleColumns,
  type Column,
  type MenuItem,
  type Selection,
  type Sort,
} from '../lib/dataTable'
import type { Box } from '../lib/place'
import { useCommands } from '../lib/shortcuts'

const props = defineProps<{
  label: string
  /** the rows shown, in their order (sorted, filtered and cut into pages by the page) */
  rows: readonly T[]
  columns: readonly Column<K>[]
  rowKey: (r: T) => string
  /** the row's name, for its checkbox and menu */
  rowName: (r: T) => string
  /** without it no head shows an order (the rows come sorted from the server) */
  sort?: Sort<K>
  /** without it the table has no checkboxes */
  selection?: Selection
  /** the row that is open beside the table */
  openKey?: string
  menu?: (r: T) => MenuItem[]
  rowClass?: (r: T) => string
  /** still loading: empty rows of the same height */
  loading?: boolean
  /** other rows are on their way */
  busy?: boolean
  /** the rows are not the ones that were asked for (yet, or because that failed): they are dimmed */
  stale?: boolean
}>()
const emit = defineEmits<{
  sort: [K]
  'update:selection': [Selection]
  /** `focus`: opened with the keyboard, the focus may follow */ open: [key: string, focus: boolean]
}>()
defineSlots<{
  cell(p: { row: T; col: K; width: number }): unknown
  /** one visible action at most */ action?(p: { row: T; width: number }): unknown
}>()

const { t } = useI18n()
const box = ref<HTMLElement>()
const menuEl = ref<InstanceType<typeof RowMenu>>()
const width = ref(0)
let watcher: ResizeObserver | undefined
onMounted(() => {
  width.value = box.value!.clientWidth
  watcher = new ResizeObserver(() => {
    if (box.value) width.value = box.value.clientWidth
  })
  watcher.observe(box.value!)
})
onBeforeUnmount(() => watcher?.disconnect())

const cols = computed(() => visibleColumns(props.columns, width.value))
const order = computed(() => props.rows.map(props.rowKey))
const picked = computed(() => (props.selection ? allState(props.selection, order.value) : 'none'))

// one tab stop for all rows: the arrows move it
const active = ref<string | null>(null)
watch(
  order,
  (now, before) => {
    active.value = rowAfterChange(active.value, before ?? [], now)
  },
  { immediate: true },
)
const rowEl = (key: string) => box.value?.querySelector<HTMLElement>(`tr[data-key="${CSS.escape(key)}"]`)
function focusRow(key: string | null = active.value) {
  if (key === null) return
  active.value = key
  void nextTick(() => {
    const el = rowEl(key)
    el?.focus({ preventScroll: true })
    el?.scrollIntoView({ block: 'nearest' })
  })
}
// a live list moves its rows, and a row that is moved or goes loses the focus
let hadFocus = false
onBeforeUpdate(() => {
  hadFocus =
    !!(document.activeElement as HTMLElement | null)?.closest('tr[data-key]') &&
    !!box.value?.contains(document.activeElement)
})
onUpdated(() => {
  if (hadFocus && document.activeElement === document.body && active.value !== null)
    rowEl(active.value)?.focus({ preventScroll: true })
})

const select = (s: Selection) => emit('update:selection', s)
function openMenu(row: T, at: Box) {
  const key = props.rowKey(row)
  active.value = key
  menuEl.value?.show(
    props.menu?.(row) ?? [],
    t('table.menu', { name: props.rowName(row) }),
    props.rowName(row),
    at,
    rowEl(key) ?? null,
  )
}
function onContext(e: MouseEvent, row: T) {
  if (!props.menu) return
  e.preventDefault()
  // the keyboard's own menu key comes without a place
  if (!e.clientX && !e.clientY) return openMenu(row, (e.currentTarget as HTMLElement).getBoundingClientRect())
  openMenu(row, { left: e.clientX, right: e.clientX, top: e.clientY - 6, bottom: e.clientY - 6 })
}
function onClick(e: MouseEvent, key: string) {
  const link = (e.target as HTMLElement).closest('a')
  if (link && (e.ctrlKey || e.metaKey)) return // a new tab
  if (link) e.preventDefault()
  active.value = key
  if (props.selection && e.shiftKey) return select(rangeTo(props.selection, order.value, key))
  if (props.selection && (e.ctrlKey || e.metaKey)) return select(toggleRow(props.selection, key))
  emit('open', key, false)
}
function onCheck(e: MouseEvent, key: string) {
  active.value = key
  select(e.shiftKey ? rangeTo(props.selection!, order.value, key) : toggleRow(props.selection!, key))
  // the browser flips the box by itself; a range can leave the row as it was, and then nothing is drawn anew
  const input = e.currentTarget as HTMLInputElement
  void nextTick(() => {
    input.checked = !!props.selection?.ids.has(key)
  })
}
function onKey(e: KeyboardEvent) {
  const tr = e.target as HTMLElement
  const key = tr.dataset.key
  if (key === undefined) return // a button in the row has its own keys
  const at = order.value.indexOf(key)
  const page = Math.max(1, Math.floor((box.value!.clientHeight - 28) / 40) - 1)
  const a = tableKey(e, at, order.value.length, page)
  if (
    a.type === 'none' ||
    (!props.selection && (a.type === 'toggle' || a.type === 'all')) ||
    (!props.menu && a.type === 'menu')
  )
    return
  e.preventDefault()
  if (a.type === 'open') emit('open', key, true)
  else if (a.type === 'toggle') select(toggleRow(props.selection!, key))
  else if (a.type === 'all') select(toggleAll(props.selection!, order.value))
  else if (a.type === 'menu') openMenu(props.rows[at]!, tr.getBoundingClientRect())
  else if (a.type === 'move') {
    const to = order.value[a.to]!
    if (a.extend && props.selection) select(rangeTo(props.selection, order.value, to, key))
    focusRow(to)
  }
}
/** Brings a row into sight (a link leads to it) and makes it the one the keyboard starts from. */
function showRow(key: string) {
  active.value = key
  void nextTick(() => rowEl(key)?.scrollIntoView({ block: 'center' }))
}
defineExpose({
  focusRow: (key?: string | null) => focusRow(key ?? undefined),
  showRow,
  /** another page: its first row */ toTop: () => box.value?.scrollTo({ top: 0 }),
})

// they work where the table has the focus; the palette lists them
useCommands(() => [
  { id: 'table-move', group: 'table', label: t('table.move'), keys: 'ArrowDown' },
  { id: 'table-open', group: 'table', label: t('table.open'), keys: 'Enter' },
  ...(props.selection
    ? [
        { id: 'table-toggle', group: 'table' as const, label: t('table.toggle'), keys: ' ' },
        { id: 'table-range', group: 'table' as const, label: t('table.range'), keys: 'shift+ArrowDown' },
        { id: 'table-all', group: 'table' as const, label: t('table.all'), keys: 'mod+a' },
      ]
    : []),
  ...(props.menu ? [{ id: 'table-menu', group: 'table' as const, label: t('table.openMenu'), keys: 'shift+F10' }] : []),
  { id: 'table-esc', group: 'table', label: t('table.esc'), keys: 'Escape' },
])
</script>

<template>
  <div
    ref="box"
    class="relative min-h-0 overflow-auto rounded-lg border border-border bg-surface [scroll-padding-top:28px]"
    data-testid="data-table"
  >
    <table
      class="dt"
      role="grid"
      :aria-label="label"
      :aria-multiselectable="selection ? true : undefined"
      :aria-busy="loading || busy || undefined"
    >
      <thead>
        <tr>
          <th v-if="selection" scope="col" class="w-[36px]">
            <input
              type="checkbox"
              :checked="picked === 'all'"
              :indeterminate="picked === 'some'"
              :disabled="!rows.length"
              :aria-label="t('table.selectAll')"
              data-testid="select-all"
              @change="select(toggleAll(selection, order))"
            />
          </th>
          <th
            v-for="c in cols"
            :key="c.key"
            scope="col"
            :class="c.cls"
            :aria-sort="c.sortable ? ariaSort(sort, c.key) : undefined"
          >
            <button
              v-if="c.sortable"
              type="button"
              class="flex h-[27px] w-full items-center gap-[2px] bg-transparent px-[8px] font-semibold hover:text-text focus-visible:-outline-offset-2"
              :class="[c.end ? 'justify-end' : '', sort?.key === c.key ? 'text-text' : '']"
              @click="emit('sort', c.key)"
            >
              <ArrowUp
                v-if="c.end && sort?.key === c.key && sort.dir === 'asc'"
                :size="14"
                aria-hidden="true"
              /><ArrowDown v-else-if="c.end && sort?.key === c.key" :size="14" aria-hidden="true" />{{ c.label
              }}<template v-if="!c.end && sort?.key === c.key"
                ><ArrowUp v-if="sort.dir === 'asc'" :size="14" aria-hidden="true" /><ArrowDown
                  v-else
                  :size="14"
                  aria-hidden="true"
              /></template>
            </button>
            <span v-else class="block px-[8px]" :class="c.end ? 'text-end' : ''">{{ c.label }}</span>
          </th>
          <th v-if="menu || $slots.action" scope="col" class="w-px">
            <span class="sr-only">{{ t('players.actions') }}</span>
          </th>
        </tr>
      </thead>
      <tbody v-if="loading">
        <tr v-for="i in 8" :key="i" class="!cursor-default" aria-hidden="true">
          <td :colspan="cols.length + 2"><div class="skeleton h-[16px]" /></td>
        </tr>
      </tbody>
      <tbody v-else class="transition-opacity" :class="stale ? 'opacity-60 delay-150' : ''" @keydown="onKey">
        <tr
          v-for="r in rows"
          :key="rowKey(r)"
          :data-key="rowKey(r)"
          :tabindex="rowKey(r) === active ? 0 : -1"
          :aria-selected="selection ? selection.ids.has(rowKey(r)) : undefined"
          :aria-current="rowKey(r) === openKey ? 'true' : undefined"
          :class="rowClass?.(r)"
          data-testid="data-row"
          @focus="active = rowKey(r)"
          @mousedown="$event.shiftKey && $event.preventDefault()"
          @click="onClick($event, rowKey(r))"
          @contextmenu="onContext($event, r)"
        >
          <td v-if="selection" class="!p-0" @click.stop>
            <label class="flex h-[39px] w-[36px] cursor-pointer items-center justify-center"
              ><input
                type="checkbox"
                tabindex="-1"
                :checked="selection.ids.has(rowKey(r))"
                :aria-label="t('table.select', { name: rowName(r) })"
                @click="onCheck($event, rowKey(r))"
            /></label>
          </td>
          <component
            :is="c.head ? 'th' : 'td'"
            v-for="c in cols"
            :key="c.key"
            :scope="c.head ? 'row' : undefined"
            :class="[c.cls, c.end ? 'num text-end' : '']"
            ><slot name="cell" :row="r" :col="c.key" :width="width"
          /></component>
          <td v-if="menu || $slots.action" class="!pe-[4px]" @click.stop>
            <div class="flex items-center justify-end gap-[4px]">
              <slot name="action" :row="r" :width="width" />
              <button
                v-if="menu"
                type="button"
                tabindex="-1"
                class="ctl ctl-icon ctl-ghost"
                aria-haspopup="menu"
                :aria-label="t('table.menu', { name: rowName(r) })"
                data-testid="row-more"
                @click="openMenu(r, ($event.currentTarget as HTMLElement).getBoundingClientRect())"
              >
                <MoreHorizontal :size="18" aria-hidden="true" />
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
    <RowMenu ref="menuEl" />
  </div>
</template>
