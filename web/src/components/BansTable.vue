<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The bans on the desktop: table, details beside it, several lifted at once (docs/design.md "Desktop").
import { bidiSafe, nameShown } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Undo2 } from 'lucide-vue-next'
import { api, type Ban } from '../api'
import BanDetails from './BanDetails.vue'
import BulkRun from './BulkRun.vue'
import ListTable from './ListTable.vue'
import MaskedText from './MaskedText.vue'
import { confirm } from './confirm'
import { errorMessage } from '../i18n'
import {
  BAN_FILTERS,
  BAN_ORDER,
  BAN_SORTS,
  banDir,
  banPatch,
  banStatus,
  banValue,
  liftable,
  liftTargets,
  onlyThisPage,
  parseBanFilter,
  type BanFilterKey,
  type BanSort,
  type BanStart,
} from '../lib/banList'
import { NOTHING, selectionOf, sortAfterClick, sortRows, type Column, type MenuItem } from '../lib/dataTable'
import { fmtDateTime, fmtNumber } from '../lib/format'
import { maskShown } from '../lib/masker'
import { searchesSensitive } from '../lib/searchTerm'
import { usePickedPlayers } from '../lib/pickedPlayers'
import { useInFlight } from '../lib/playerActions'
import { NEW_LIST, usePagedList, useSearchText, type Entry } from '../lib/tableState'
import { fmtSort, KEY_FORMS, one, parseSort, useQueryWriter } from '../lib/urlState'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { usePrefs } from '../stores/prefs'
import { useToasts } from '../stores/toast'

const props = defineProps<{
  scopeOf: (b: Ban) => string
  /** what the phone's layout showed until now (lib/crossing.ts) */ start?: BanStart
  /** after a run: the page reads its list again, whichever layout it has by then */ reload: () => unknown
}>()
const { t } = useI18n()
const route = useRoute()
const auth = useAuth()
const fleet = useFleet()
const prefs = usePrefs()
const toasts = useToasts()
const write = useQueryWriter()
const list = ref<{ refocus: () => void }>()
const bulk = ref<{ ask: () => void; running: () => boolean }>()

/* ---- What is shown ---- */
const { q, needle, onInput } = useSearchText(write, { start: props.start?.q })
if (props.start) write(banPatch(props.start))
const filter = computed(() => parseBanFilter(one(route.query.state)))
const setFilter = (v: BanFilterKey) => write({ ...NEW_LIST, state: v === 'active' ? undefined : v }, { push: true })
const server = computed(() => one(route.query.server)) // '' any, '*' all servers only, otherwise a server id
const setServer = (v: string) => write({ ...NEW_LIST, server: v || undefined }, { push: true })
const blocked = computed(() => prefs.privacy && searchesSensitive(needle.value))
const counts = ref<Record<BanFilterKey, number> | null>(null)
const ACTIVE = { active: 'true', inactive: 'false', all: 'all' } as const
const { rows, error, busy, stale, load, paging, total, setPage, setSize } = usePagedList({
  write,
  args: () =>
    blocked.value
      ? null
      : { q: needle.value || undefined, active: ACTIVE[filter.value], serverId: server.value || undefined },
  fetch: async (a, p) => {
    const [r, ...c] = await Promise.all([
      api.bans({ ...a, ...p }),
      ...BAN_FILTERS.map((f) => api.bans({ ...a, active: ACTIVE[f], limit: 1 })),
    ])
    return { ...r, counts: { active: c[0]!.total, inactive: c[1]!.total, all: c[2]!.total } }
  },
  onLoad: (r) => {
    counts.value = r.counts
  },
})
defineExpose({ load, text: () => q.value })

const sort = computed(() => parseSort<BanSort>(route.query.sort, BAN_SORTS) ?? BAN_ORDER)
const setSort = (s: typeof BAN_ORDER) =>
  write({ sort: fmtSort(s) === fmtSort(BAN_ORDER) ? undefined : fmtSort(s) }, { push: true })
const sorted = computed(
  () =>
    rows.value &&
    (sort.value === BAN_ORDER
      ? rows.value
      : sortRows(
          rows.value,
          (b) => banValue(b, sort.value.key, props.scopeOf(b), prefs.privacy),
          sort.value.dir,
          (b) => String(b.id),
        )),
)
const entries = computed<Entry<Ban>[] | null>(
  () => sorted.value && sorted.value.map((of) => ({ id: String(of.id), joinedAt: of.createdAt, of })),
)
const pageOnly = computed(() => onlyThisPage(sort.value, BAN_ORDER, rows.value?.length ?? 0, total.value))
/** Typed by hand it is free text, and it is read out and shown in menus and questions. */
const nameOf = (b: Ban) => nameShown(prefs.privacy ? maskShown(b.name) : b.name, t('bans.unnamed'))

/** Below it the column of the states goes, and "Until" says in words that a ban does not hold any more. */
const STATUS_FROM = 800
const columns = computed<Column<BanSort>[]>(() => [
  { key: 'name', label: t('players.name'), sortable: true, head: true },
  { key: 'reason', label: t('players.reason'), sortable: true },
  { key: 'scope', label: t('bans.scope'), sortable: true, from: 640 },
  { key: 'status', label: t('fleet.colStatus'), sortable: true, from: STATUS_FROM },
  { key: 'until', label: t('bans.until'), sortable: true },
  { key: 'created', label: t('bans.created'), sortable: true, from: 960 },
  { key: 'by', label: t('bans.by'), sortable: true, from: 1160 },
  { key: 'hits', label: t('bans.hits'), sortable: true, end: true, from: 1280 },
])

/* ---- Selection: of the bans on this page ---- */
const {
  selection,
  set: setSelection,
  isPicked,
} = usePickedPlayers({
  server: ref('@bans'),
  players: computed(() => entries.value ?? []),
  complete: computed(() => !!rows.value),
  address: () => one(route.query.sel),
  write: (sel) => write({ sel }),
  form: KEY_FORMS.number,
})
const chosen = computed(() => (entries.value ?? []).filter(isPicked).map((e) => e.of))
const canLift = computed(() => auth.canAny('bans.lift'))

/* ---- Lifting ---- */
const flight = useInFlight()
const lifting = (b: Ban) => flight.busy('bans', String(b.id))
async function lift(b: Ban) {
  if (
    lifting(b) ||
    !(await confirm({
      title: t('bans.unbanTitle', { name: nameOf(b) }),
      body: t('bans.unbanBody'),
      confirmLabel: t('bans.unban'),
    }))
  )
    return
  try {
    if (await flight.once('bans', String(b.id), 'lift', () => api.unban(b.id))) toasts.ok(t('bans.unbanned'))
  } catch (e) {
    toasts.error(errorMessage(e))
  }
  await props.reload() // the layout may have changed meanwhile
  list.value?.refocus()
}
const targets = ref<Ban[]>([])
const leftOut = ref(0)
function liftChosen() {
  if (bulk.value?.running()) return
  const pick = liftTargets(entries.value ?? [], isPicked)
  targets.value = pick.targets
  leftOut.value = pick.leftOut
  bulk.value?.ask()
}
function onSettled(ok: Ban[]) {
  const gone = new Set(ok.map((b) => String(b.id)))
  setSelection(selectionOf([...selection.value.ids].filter((id) => !gone.has(id))))
}
/** Several bans can have no name: the number tells them apart. */
const nameInList = (b: Ban) => (nameShown(b.name, '') ? nameOf(b) : `${t('bans.unnamed')} #${b.id}`)
const menu = (b: Ban): MenuItem[] =>
  liftable(b)
    ? [{ key: 'lift', label: t('bans.unban'), icon: Undo2, disabled: lifting(b), run: () => void lift(b) }]
    : []
const badge = (b: Ban) => ({ active: 'badge-danger', lifted: 'badge-info', expired: '' })[banStatus(b)]
</script>

<template>
  <ListTable
    id="bans"
    ref="list"
    v-model:q="q"
    :label="t('nav.bans')"
    :search-label="t('bans.search')"
    :entries="entries"
    :name-of="nameOf"
    :columns="columns"
    :sort="sort"
    :menu="menu"
    :selection="canLift ? selection : undefined"
    :chosen="chosen.length"
    :empty="t('bans.empty')"
    :error="error"
    :busy="busy"
    :stale="stale"
    :paging="paging"
    scope="@bans"
    :form="KEY_FORMS.number"
    :write="write"
    @search="onInput"
    @sort="setSort(sortAfterClick(sort, $event, banDir))"
    @update:selection="setSelection"
    @clear="setSelection(NOTHING)"
    @retry="load"
    @page="setPage"
    @size="setSize"
  >
    <template #filters>
      <div class="dseg" role="group" :aria-label="t('fleet.colStatus')">
        <button v-for="x in BAN_FILTERS" :key="x" type="button" :aria-pressed="filter === x" @click="setFilter(x)">
          {{ t(`bans.f_${x}`) }} <span v-if="counts" class="num">{{ fmtNumber(counts[x]) }}</span>
        </button>
      </div>
      <label class="sr-only" for="bans-scope">{{ t('bans.scopeFilter') }}</label>
      <select
        id="bans-scope"
        class="fld max-w-[220px] flex-[0_1_auto]"
        :value="server"
        @change="setServer(($event.target as HTMLSelectElement).value)"
      >
        <option value="">{{ t('bans.scopeFilter') }}</option>
        <option value="*">{{ t('bans.allServers') }}</option>
        <option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ bidiSafe(s.name) }}</option>
      </select>
      <p v-if="blocked" class="m-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p>
    </template>
    <template #bulk
      ><button type="button" class="ctl" :disabled="!chosen.some(liftable)" data-testid="bulk-lift" @click="liftChosen">
        <Undo2 :size="16" aria-hidden="true" />{{ t('bans.unban') }}
      </button></template
    >
    <template #cell="{ row: b, col, width }">
      <span v-if="col === 'name'" class="flex items-center gap-[6px]"
        ><span class="max-w-[220px] truncate font-semibold" :class="b.active ? '' : 'text-muted'" dir="auto">{{
          bidiSafe(nameOf(b))
        }}</span></span
      >
      <span v-else-if="col === 'reason'" class="block max-w-[clamp(140px,18vw,420px)] truncate" dir="auto"
        ><MaskedText plain :text="b.reason"
      /></span>
      <span v-else-if="col === 'scope'" class="block max-w-[220px] truncate" dir="auto">{{
        bidiSafe(scopeOf(b))
      }}</span>
      <span v-else-if="col === 'status'" class="badge" :class="badge(b)">{{ t(`bans.s_${banStatus(b)}`) }}</span>
      <template v-else-if="col === 'until' && width < STATUS_FROM && !b.active">{{
        t(`bans.s_${banStatus(b)}`)
      }}</template>
      <template v-else-if="col === 'until'">{{ b.expiresAt ? fmtDateTime(b.expiresAt) : t('duration.perm') }}</template>
      <template v-else-if="col === 'created'">{{ fmtDateTime(b.createdAt) }}</template>
      <bdi v-else-if="col === 'by'">{{ bidiSafe(b.createdBy || '–') }}</bdi>
      <template v-else>{{ fmtNumber(b.hits) }}</template>
    </template>
    <template v-if="canLift" #action="{ row: b, width }"
      ><button
        v-if="width >= 1060 && liftable(b)"
        type="button"
        tabindex="-1"
        class="ctl"
        :aria-disabled="lifting(b) || undefined"
        data-testid="row-lift"
        @click="lift(b)"
      >
        {{ t('bans.unban') }}
      </button></template
    >
    <template #pane="{ row: b }">
      <p class="m-0 [overflow-wrap:anywhere]">
        <span class="badge me-[6px]" :class="badge(b)">{{ t(`bans.s_${banStatus(b)}`) }}</span><MaskedText
          :text="b.reason"
        />
      </p>
      <BanDetails :b="b" :scope="scopeOf(b)" />
      <div v-if="liftable(b)">
        <button
          type="button"
          class="ctl"
          :aria-disabled="lifting(b) || undefined"
          data-testid="pane-lift"
          @click="lift(b)"
        >
          <Undo2 :size="16" aria-hidden="true" />{{ t('bans.unban') }}
        </button>
      </div>
    </template>
    <template v-if="pageOnly" #note
      ><p class="m-0 flex items-center gap-[8px] text-muted" role="note" data-testid="page-sorted">
        {{ t('table.pageSort')
        }}<button type="button" class="ctl" @click="setSort(BAN_ORDER)">{{ t('table.newest') }}</button>
      </p></template
    >
  </ListTable>
  <BulkRun
    ref="bulk"
    :title="t('bulk.titleN', { action: t('bans.unban'), n: targets.length })"
    :targets="targets"
    :name-of="nameInList"
    :sender="() => (b: Ban) => api.unban(b.id)"
    :after="reload"
    @settled="onSettled"
    @closed="list?.refocus()"
  >
    <template #before
      ><p v-if="leftOut" class="m-0 text-muted">{{ t('bulk.leftOut', { n: leftOut }) }}</p>
      <p class="m-0 text-muted">{{ t('bans.unbanBody') }}</p></template
    >
  </BulkRun>
</template>
