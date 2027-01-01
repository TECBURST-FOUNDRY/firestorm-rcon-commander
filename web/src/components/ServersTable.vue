<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The servers on the desktop: table, details beside it, one action for several (docs/design.md "Desktop"). The list is
// live and complete. What can be done with a server is in lib/serverActions.ts.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ArrowUpCircle,
  Clock,
  Download,
  ExternalLink,
  MoreHorizontal,
  Play,
  RotateCw,
  Square,
  Timer,
  X,
} from 'lucide-vue-next'
import { type ServerSummary } from '../api'
import BulkRun from './BulkRun.vue'
import ListTable from './ListTable.vue'
import MaskedText from './MaskedText.vue'
import PlayerMeter from './PlayerMeter.vue'
import RowMenu from './RowMenu.vue'
import ServerBadges from './ServerBadges.vue'
import StatePill from './StatePill.vue'
import { errorMessage, iso, isoList } from '../i18n'
import { targetsOf } from '../lib/bulk'
import { NOTHING, selectionOf, sortAfterClick, sortRows, type Column, type MenuItem } from '../lib/dataTable'
import { store } from '../lib/format'
import { ONE_FOR_ALL, usePickedPlayers } from '../lib/pickedPlayers'
import { Refused, useInFlight } from '../lib/playerActions'
import {
  controllable,
  crowdLines,
  endsGames,
  mayRun,
  mayRunBulk,
  playersOn,
  runTargets,
  SERVER_ACTIONS,
  type ServerRun,
} from '../lib/serverActions'
import { runServer } from '../lib/serverRun'
import {
  ALL_SERVERS,
  fillOf,
  filterServers,
  fmtServerFilter,
  isFiltered,
  parseServerFilter,
  playersIn,
  savedServerSort,
  SERVER_SORTS,
  serverDir,
  serverValue,
  type ServerFilter,
  type ServerSort,
  type ServerStart,
} from '../lib/serverList'
import { useSearchText, type Entry } from '../lib/tableState'
import { vTip } from '../lib/tip'
import { fmtSort, KEY_FORMS, one, parseSort, useQueryWriter } from '../lib/urlState'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { usePrefs } from '../stores/prefs'
import { useToasts } from '../stores/toast'

const props = defineProps<{ /** what the phone's layout showed until now (lib/crossing.ts) */ start?: ServerStart }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuth()
const fleet = useFleet()
const prefs = usePrefs()
const toasts = useToasts()
const write = useQueryWriter()
const list = ref<{ refocus: () => void }>()
const bulk = ref<{ ask: () => void; running: () => boolean }>()
const more = ref<InstanceType<typeof RowMenu>>()

/* ---- What is shown ---- */
// "online" and "has players" are remembered, for the phone too (FleetView.vue); the address wins over it
const ONLINE = 'panel.fleet.online',
  PLAYERS = 'panel.fleet.hasPlayers',
  SORT = 'panel.fleet.tableSort'
if (props.start) write(fmtServerFilter(props.start.filter))
else if (!['q', 'state', 'players', 'update', 'tag', 'sort', 'sel', 'open'].some((k) => k in route.query)) {
  const was: ServerFilter = {
    ...ALL_SERVERS,
    state: store.get(ONLINE) === '1' ? 'online' : 'all',
    players: store.get(PLAYERS) === '1',
  }
  if (isFiltered(was)) write(fmtServerFilter(was))
}
const { q, onInput, clear: clearText } = useSearchText(write, { wait: 200, reset: {}, start: props.start?.q })
defineExpose({ text: () => q.value })
const filter = computed(() => parseServerFilter(route.query))
function setFilter(p: Partial<ServerFilter>) {
  const f = { ...filter.value, ...p }
  store.set(ONLINE, f.state === 'online' ? '1' : '0')
  store.set(PLAYERS, f.players ? '1' : '0')
  write(fmtServerFilter(f), { push: true })
}
const filtered = computed(() => !!q.value.trim() || isFiltered(filter.value))
function clearAll() {
  clearText()
  setFilter(ALL_SERVERS)
  list.value?.refocus()
}

const saved = ref(savedServerSort(store.get(SORT), store.get('panel.fleet.sort')))
const sort = computed(() => parseSort<ServerSort>(route.query.sort, SERVER_SORTS) ?? saved.value)
function setSort(k: ServerSort) {
  const s = sortAfterClick(sort.value, k, serverDir)
  saved.value = s
  store.set(SORT, fmtSort(s))
  write({ sort: fmtSort(s) }, { push: true })
}

const entry = (of: ServerSummary): Entry<ServerSummary> => ({ id: of.id, joinedAt: ONE_FOR_ALL, of })
const known = computed(() => fleet.all.map(entry))
const entries = computed(() =>
  fleet.loaded
    ? sortRows(
        filterServers(fleet.all, q.value, filter.value, prefs.privacy),
        (s) => serverValue(s, sort.value.key),
        sort.value.dir,
        (s) => `${s.name} ${s.id}`,
      ).map(entry)
    : null,
)

const columns = computed<Column<ServerSort | 'tags' | 'host'>[]>(() => [
  { key: 'name', label: t('fleet.colName'), sortable: true, head: true },
  { key: 'state', label: t('fleet.colStatus'), sortable: true },
  { key: 'map', label: t('fleet.colMap'), sortable: true, from: 640 },
  { key: 'players', label: t('fleet.colPlayers'), sortable: true },
  { key: 'fill', label: t('fleet.colFill'), sortable: true, end: true, from: 800 },
  { key: 'version', label: t('fleet.colVersion'), sortable: true, from: 960 },
  { key: 'tags', label: t('fleet.colTags'), from: 1140 },
  { key: 'service', label: t('server.service'), sortable: true, from: 1300 },
  { key: 'host', label: t('fleet.colHost'), from: 1500 },
])

/* ---- Selection: the servers the user may start, stop or update ---- */
const canSelect = computed(() => fleet.all.some((s) => controllable(s, auth.can)))
// without the stream a server that is missing may still be there
const {
  selection,
  set: setSelection,
  isPicked,
} = usePickedPlayers({
  server: ref('@fleet'),
  players: known,
  complete: computed(() => fleet.loaded && fleet.status === 'open'),
  address: () => one(route.query.sel),
  write: (sel) => write({ sel }),
  form: KEY_FORMS.server,
})
const chosen = computed(() => (entries.value ?? []).filter(isPicked).map((e) => e.of))

/* ---- Start, stop, restart, the queue ---- */
const LOOK: Record<ServerRun, { label: string; icon: Component }> = {
  start: { label: 'service.start', icon: Play },
  stop: { label: 'service.stop', icon: Square },
  restart: { label: 'service.restart', icon: RotateCw },
  restart_when_empty: { label: 'service.restartEmpty', icon: Timer },
  update_when_empty: { label: 'service.updateEmpty', icon: Download },
  cancel_pending: { label: 'fleet.cancelQueued', icon: X },
}
const flight = useInFlight()
const busy = (s: ServerSummary) => flight.busy('servers', s.id)
/** What throws nobody out runs at once for one server, as on its own page. */
async function runOne(a: ServerRun, s: ServerSummary) {
  if (endsGames(a)) return ask(a, s)
  try {
    if (await flight.once('servers', s.id, a, () => runServer(a, s.id, { bulk: false })))
      toasts.ok(t(`service.done_${a}`), s.name)
  } catch (e) {
    toasts.error(
      e instanceof Refused ? e.message : errorMessage(e),
      (e as { params?: { output?: string } }).params?.output,
    )
  }
  list.value?.refocus()
}
/** The answer changes the buttons: the second click of a double click would hit "cancel" where "restart when empty" was. */
const paneRun = (e: MouseEvent, a: ServerRun, s: ServerSummary) => {
  if (e.detail < 2 && !busy(s)) void runOne(a, s)
}
const action = ref<ServerRun>('start')
const targets = ref<ServerSummary[]>([])
const leftOut = ref(0)
/** asked from the row's menu or its details, not for the selection */
const single = ref(false)
const title = computed(() => {
  const label = t(LOOK[action.value].label)
  return single.value || targets.value.length + leftOut.value === 1
    ? label
    : t('bulk.titleN', { action: label, n: targets.value.length })
})
/** Who is on them at this moment, not when the question was opened. */
const onThem = computed(() => targets.value.map((s) => fleet.byId(s.id)))
const crowd = computed(() => crowdLines(onThem.value, targets.value.length === 1))
/** `one`: that server, else the selected ones. */
function ask(a: ServerRun, one?: ServerSummary) {
  if (bulk.value?.running()) return
  action.value = a
  single.value = !!one
  const pick = one
    ? targetsOf(
        [entry(one)],
        () => true,
        (s) => mayRun(a, s, auth.can),
      )
    : runTargets(a, entries.value ?? [], isPicked, auth.can)
  targets.value = pick.targets
  leftOut.value = pick.leftOut
  bulk.value?.ask()
}
function onSettled(ok: ServerSummary[]) {
  const done = new Set(ok.map((s) => s.id))
  setSelection(selectionOf([...selection.value.ids].filter((id) => !done.has(id))))
}
const sender = () => {
  const a = action.value,
    bulk = !single.value
  // what the question showed: the store may know more already and tell it a moment later (stores/fleet.ts, schedule)
  const seen = new Map(
    targets.value.map((s, i) => {
      const then = onThem.value[i]
      return [s.id, then ? playersOn(then) : null]
    }),
  )
  return (s: ServerSummary, stopped: () => boolean) => runServer(a, s.id, { bulk, seen: seen.get(s.id), stopped })
}

const offered = (s: ServerSummary) => SERVER_ACTIONS.filter((a) => mayRun(a, s, auth.can))
const item = (a: ServerRun, disabled: boolean, run: () => void): MenuItem => ({
  key: a,
  label: t(LOOK[a].label),
  icon: LOOK[a].icon,
  danger: a === 'stop',
  disabled,
  run,
})
const page = (s: ServerSummary) => `/servers/${s.id}`
const menu = (s: ServerSummary): MenuItem[] => [
  { key: 'server', label: t('fleet.open'), icon: ExternalLink, run: () => void router.push(page(s)) },
  ...offered(s).map((a, i) => ({ ...item(a, busy(s), () => void runOne(a, s)), apart: i === 0 })),
]
const forChosen = (a: ServerRun) => chosen.value.some((s) => mayRunBulk(a, s, auth.can))
const BAR = ['start', 'stop', 'restart'] as const
const QUEUE = ['restart_when_empty', 'update_when_empty', 'cancel_pending'] as const
function openMore(e: MouseEvent) {
  const b = e.currentTarget as HTMLElement
  void more.value?.show(
    QUEUE.map((a) => item(a, !forChosen(a), () => ask(a))),
    t('common.more'),
    t('bulk.selected', { n: chosen.value.length }),
    b.getBoundingClientRect(),
    b,
  )
}
</script>

<template>
  <ListTable
    id="fleet"
    ref="list"
    v-model:q="q"
    :label="t('nav.fleet')"
    :search-label="t('fleet.search')"
    :entries="entries"
    :known="known"
    :name-of="(s: ServerSummary) => s.name"
    :columns="columns"
    :sort="sort"
    :menu="menu"
    :selection="canSelect ? selection : undefined"
    :chosen="chosen.length"
    :empty="t('fleet.noMatch')"
    scope="@fleet"
    :form="KEY_FORMS.server"
    :write="write"
    @search="onInput"
    @sort="
      (k) => {
        if (k !== 'tags' && k !== 'host') setSort(k)
      }
    "
    @update:selection="setSelection"
    @clear="setSelection(NOTHING)"
  >
    <template #filters>
      <div class="dseg" role="group" :aria-label="t('fleet.colStatus')">
        <button type="button" :aria-pressed="filter.state === 'all'" @click="setFilter({ state: 'all' })">
          {{ t('players.all') }}
        </button>
        <button type="button" :aria-pressed="filter.state === 'online'" @click="setFilter({ state: 'online' })">
          {{ t('fleet.fOnline') }}
        </button>
        <button type="button" :aria-pressed="filter.state === 'offline'" @click="setFilter({ state: 'offline' })">
          {{ t('fleet.fOffline') }}
        </button>
      </div>
      <div class="dseg" role="group" :aria-label="t('fleet.filters')">
        <button type="button" :aria-pressed="filter.players" @click="setFilter({ players: !filter.players })">
          {{ t('fleet.fPlayers') }}
        </button>
        <button type="button" :aria-pressed="filter.update" @click="setFilter({ update: !filter.update })">
          {{ t('fleet.fUpdate') }}
        </button>
      </div>
      <template v-if="fleet.tags.length || filter.tag">
        <label class="sr-only" for="fleet-tag">{{ t('fleet.tag') }}</label>
        <select
          id="fleet-tag"
          class="fld max-w-[160px]"
          :value="filter.tag"
          @change="setFilter({ tag: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">{{ t('fleet.allTags') }}</option>
          <option v-if="filter.tag && !fleet.tags.includes(filter.tag)" :value="filter.tag">
            #{{ bidiSafe(filter.tag) }}
          </option>
          <option v-for="x in fleet.tags" :key="x" :value="x">#{{ bidiSafe(x) }}</option>
        </select>
      </template>
      <button v-if="filtered" type="button" class="ctl ctl-ghost" data-testid="fleet-clear" @click="clearAll">
        <X :size="16" aria-hidden="true" />{{ t('fleet.clearFilters') }}
      </button>
    </template>
    <template #bulk>
      <button
        v-for="a in BAR"
        :key="a"
        type="button"
        class="ctl"
        :disabled="!forChosen(a)"
        :data-testid="`bulk-${a}`"
        @click="ask(a)"
      >
        <component :is="LOOK[a].icon" :size="16" aria-hidden="true" />{{ t(LOOK[a].label) }}
      </button>
      <button
        type="button"
        class="ctl ctl-icon"
        aria-haspopup="menu"
        :aria-label="t('players.more')"
        data-testid="bulk-more"
        @click="openMore"
      >
        <MoreHorizontal :size="18" aria-hidden="true" />
      </button>
    </template>
    <template #cell="{ row: s, col }">
      <RouterLink
        v-if="col === 'name'"
        :to="page(s)"
        tabindex="-1"
        class="inline-block max-w-[clamp(210px,18vw,420px)] truncate align-middle font-semibold text-text no-underline hover:underline"
        @click.stop
        dir="auto"
        >{{ bidiSafe(s.name) }}</RouterLink
      >
      <span v-else-if="col === 'state'" class="flex max-w-[clamp(112px,11vw,260px)] items-center font-semibold"
        ><StatePill :state="s.state" compact /><span class="ms-[8px] truncate" aria-hidden="true">{{
          t(`state.${s.state}`)
        }}</span></span
      >
      <span v-else-if="col === 'map'" class="block max-w-[200px] truncate" dir="auto">{{
        bidiSafe(s.map || '–')
      }}</span>
      <template v-else-if="col === 'players'"
        ><PlayerMeter v-if="s.state === 'online'" :players="playersIn(s)" :max="s.maxPlayers" /><span
          v-else
          class="text-muted"
          >–</span
        ></template
      >
      <template v-else-if="col === 'fill'">{{ s.playersKnown ? iso(`${fillOf(s)} %`) : '–' }}</template>
      <span v-else-if="col === 'version'" class="flex items-center gap-[6px]"
        ><bdi>{{ bidiSafe(s.versionName || s.build || '–') }}</bdi>
        <!-- the words are in the details: three badges side by side would push the other columns out -->
        <span v-if="s.updateAvailable" v-tip="t('fleet.fUpdate')" class="text-warn"
          ><ArrowUpCircle :size="16" aria-hidden="true" /><span class="sr-only">{{ t('fleet.fUpdate') }}</span></span
        >
        <span v-if="s.pending" v-tip="t(`pending.${s.pending.kind}`)" class="text-info"
          ><Clock :size="16" aria-hidden="true" /><span class="sr-only">{{
            t(`pending.${s.pending.kind}`)
          }}</span></span
        ></span
      >
      <span v-else-if="col === 'tags'" class="block max-w-[200px] truncate text-muted" dir="auto">{{
        isoList(
          s.tags.map((x) => `#${x}`),
          ' ',
        ) || '–'
      }}</span>
      <template v-else-if="col === 'service'">{{ s.runtime === 'systemd' ? t(`service.${s.service}`) : '–' }}</template>
      <span v-else class="mono"><MaskedText :text="s.host" /></span>
    </template>
    <template #pane="{ row: s }">
      <p class="m-0 flex flex-wrap items-center gap-x-[12px] gap-y-[6px]">
        <StatePill :state="s.state" /><PlayerMeter
          v-if="s.state === 'online'"
          :players="playersIn(s)"
          :max="s.maxPlayers"
        /><ServerBadges :s="s" />
      </p>
      <div class="flex flex-wrap gap-[8px]">
        <RouterLink :to="page(s)" class="ctl" data-testid="pane-server"
          ><ExternalLink :size="16" aria-hidden="true" />{{ t('fleet.open') }}</RouterLink
        >
        <button
          v-for="a in offered(s)"
          :key="a"
          type="button"
          class="ctl"
          :aria-disabled="busy(s) || undefined"
          :data-testid="`pane-${a}`"
          @click="paneRun($event, a, s)"
        >
          <component
            :is="LOOK[a].icon"
            :size="16"
            :class="a === 'stop' ? 'text-danger-text' : ''"
            aria-hidden="true"
          />{{ t(LOOK[a].label) }}
        </button>
      </div>
      <p v-if="s.pending" class="m-0" role="status">{{ t(`pending.${s.pending.kind}Long`) }}</p>
      <dl
        class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[4px] [&>dd]:m-0 [&>dd]:[overflow-wrap:anywhere]"
      >
        <dt class="text-muted">{{ t('fleet.colMap') }}</dt>
        <dd dir="auto">{{ bidiSafe(s.map || '–') }}</dd>
        <dt class="text-muted">{{ t('server.service') }}</dt>
        <dd>{{ s.runtime === 'systemd' ? t(`service.${s.service}`) : '–' }}</dd>
        <dt class="text-muted">{{ t('fleet.colHost') }}</dt>
        <dd class="mono"><MaskedText :text="s.host" /></dd>
        <dt class="text-muted">{{ t('fleet.colTags') }}</dt>
        <dd>
          {{
            isoList(
              s.tags.map((x) => `#${x}`),
              ' ',
            ) || '–'
          }}
        </dd>
      </dl>
    </template>
    <template #note
      ><p v-if="fleet.loaded" class="m-0 text-muted" role="status">
        {{ t('fleet.shown', { n: entries?.length ?? 0, total: fleet.totals.servers }) }}
      </p></template
    >
  </ListTable>
  <RowMenu ref="more" />
  <BulkRun
    ref="bulk"
    :title="title"
    :targets="targets"
    :name-of="(s: ServerSummary) => s.name"
    :sender="sender"
    :single="single"
    :danger="endsGames(action)"
    @settled="onSettled"
    @closed="list?.refocus()"
  >
    <template #before>
      <p v-if="leftOut" class="m-0 text-muted">{{ t('bulk.leftOut', { n: leftOut }) }}</p>
      <div v-if="endsGames(action)" class="flex flex-col gap-1 font-semibold" data-testid="players-on">
        <p v-for="l in crowd" :key="l.key" class="m-0">{{ t(l.key, { n: l.n }) }}</p>
      </div>
      <p v-else-if="action === 'restart_when_empty' || action === 'update_when_empty'" class="m-0 text-muted">
        {{ t('service.whenEmptyHint') }}
      </p>
    </template>
  </BulkRun>
</template>
