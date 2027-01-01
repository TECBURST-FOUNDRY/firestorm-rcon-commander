<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The players of a server on the desktop: table, details beside it, one action for several. What is shown (search, team,
// order, page, selection, the open player) stands in the address, without any identifier (lib/urlState.ts).
import { bidiSafe, playerShown } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ArrowLeftRight,
  Ban as BanIcon,
  Bot,
  Eye,
  EyeOff,
  LogOut,
  MessageSquare,
  MoreHorizontal,
  ShieldCheck,
  ShieldOff,
  ShieldPlus,
  Skull,
  TriangleAlert,
  Users,
  Volume2,
  VolumeX,
} from 'lucide-vue-next'
import type { Player } from '../api'
import BulkPlayers, { type BulkKind } from './BulkPlayers.vue'
import IdList from './IdList.vue'
import ListTable from './ListTable.vue'
import PlayerDialogs from './PlayerDialogs.vue'
import RowMenu from './RowMenu.vue'
import Sensitive from './Sensitive.vue'
import TeamBadge from './TeamBadge.vue'
import { heldEnter } from '../lib/bulk'
import { NOTHING, selectionOf, type Column, type MenuItem } from '../lib/dataTable'
import { fmtNumber, fmtRelative } from '../lib/format'
import { keyed } from '../lib/keys'
import { clampPage, DEFAULT_PAGE_SIZE, offsetOf, parsePage, parsePageSize } from '../lib/paging'
import { useServerPerms } from '../lib/perms'
import { usePickedPlayers } from '../lib/pickedPlayers'
import { filterPlayers, type PlayerList, type TeamFilter } from '../lib/playerList'
import { SORT_KEYS, fmtKd, loadSort, nextSort, saveSort, sortPlayers, type SortKey } from '../lib/playerSort'
import { useServer } from '../lib/serverContext'
import { useSearchText, useServerAddress, type Entry } from '../lib/tableState'
import { fmtSort, KEY_FORMS, one, parseSort, patched, shareable, useQueryWriter } from '../lib/urlState'
import { useFleet } from '../stores/fleet'
import { iso, isoList } from '../i18n'

const props = defineProps<{ live: PlayerList }>()
const { all, counts, namesOf, target } = props.live
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const ctx = useServer()
const fleet = useFleet()
const perms = useServerPerms()
const write = useQueryWriter()
const table = ref<{ refocus: () => void }>()
const dlg = ref<InstanceType<typeof PlayerDialogs>>()
const bulk = ref<InstanceType<typeof BulkPlayers>>()
const more = ref<InstanceType<typeof RowMenu>>()

/* ---- What is shown ---- */
const team = computed<TeamFilter>(() => {
  const v = one(route.query.team)
  return v === 'GDI' || v === 'Nod' ? v : 'all'
})
const setTeam = (v: TeamFilter) => write({ team: v === 'all' ? undefined : v, page: undefined }, { push: true })
// the address wins over what this browser remembers
const saved = ref(loadSort())
const sort = computed(() => parseSort<SortKey>(route.query.sort, SORT_KEYS) ?? saved.value)
function sortBy(k: SortKey) {
  const s = nextSort(sort.value, k)
  saved.value = s
  saveSort(s)
  write({ sort: fmtSort(s), page: undefined }, { push: true })
}

// a link somebody made by hand: a text that could be an identifier is not taken from it
const { q, onInput } = useSearchText(write, {
  wait: 200,
  reset: { page: undefined },
  take: shareable,
  stays: useServerAddress('', 'players'),
})

const list = computed(() => sortPlayers(filterPlayers(all.value, q.value, team.value), sort.value))
const size = ref(
  (() => {
    try {
      return parsePageSize(localStorage.getItem('panel.pageSize.players'))
    } catch {
      return DEFAULT_PAGE_SIZE
    }
  })(),
)
function setSize(n: number) {
  size.value = n
  try {
    localStorage.setItem('panel.pageSize.players', String(n))
  } catch {
    /* private mode */
  }
  write({ page: undefined })
}
const page = computed(() => clampPage(parsePage(route.query.page), list.value.length, size.value))
const entry = (of: Player): Entry<Player> => ({ id: of.id, name: of.name, joinedAt: of.joinedAt, of })
const known = computed(() => all.value.map(entry))
const entries = computed(
  () =>
    ctx.detail.value &&
    list.value.slice(offsetOf(page.value, size.value), offsetOf(page.value, size.value) + size.value).map(entry),
)
const setPage = (n: number) => write({ page: n > 1 ? String(n) : undefined }, { push: true })
/** The page the player is on; a filter may hide her. */
function toPage(id: string) {
  const at = list.value.findIndex((p) => p.id === id)
  const n = Math.floor(at / size.value) + 1
  if (at >= 0 && n !== page.value) write({ page: n > 1 ? String(n) : undefined })
}
const online = computed(() => ctx.summary.value?.state === 'online')

const columns = computed<Column<SortKey | 'ip' | 'joined'>[]>(() => [
  { key: 'name', label: t('players.name'), sortable: true, head: true },
  { key: 'team', label: t('players.teamCol'), sortable: true },
  { key: 'score', label: t('players.score'), sortable: true, end: true },
  { key: 'kd', label: 'K/D', sortable: true, end: true },
  { key: 'kills', label: t('players.kills'), sortable: true, end: true, from: 1000 },
  { key: 'deaths', label: t('players.deaths'), sortable: true, end: true, from: 1000 },
  { key: 'ping', label: t('players.ping'), sortable: true, end: true },
  {
    key: 'ip',
    label: 'IP',
    from: all.value.some((p) => p.ip?.includes(':')) ? 860 : 720 /* an IPv6 is 130 px wider */,
  },
  { key: 'joined', label: t('players.joined'), from: 1200 },
])
const onSort = (k: SortKey | 'ip' | 'joined') => {
  if (k !== 'ip' && k !== 'joined') sortBy(k)
}

/* ---- Selection: by the player's number and who she is (lib/pickedPlayers.ts) ---- */
const complete = computed(() => online.value && fleet.status === 'open')
const {
  selection,
  set: setSelection,
  isPicked,
} = usePickedPlayers({
  server: ctx.id,
  players: all,
  complete,
  address: () => one(route.query.sel),
  write: (sel) => write({ sel }),
})
/** Only who is in sight under the filter: nobody is kicked whom the list does not show. */
const chosen = computed(() => list.value.filter(isPicked))
const href = (p: Player) =>
  router.resolve({ path: route.path, query: patched(route.query, { player: p.id, sel: undefined, page: undefined }) })
    .href

/* ---- Actions: each only with its permission on this server (the server checks again) ---- */
function actions(p: Player): MenuItem[] {
  const d = dlg.value
  const go = target(p)
  return [
    ...(perms.can('players.kick')
      ? [{ key: 'kick', label: t('players.kick'), icon: LogOut, run: () => d?.show('kick', go) }]
      : []),
    ...(perms.can('players.mute')
      ? [
          {
            key: 'mute',
            label: p.muted ? t('players.unmute') : t('players.mute'),
            icon: p.muted ? Volume2 : VolumeX,
            run: () => void d?.toggleMute(go),
          },
        ]
      : []),
    ...(perms.can('players.message')
      ? [
          { key: 'warn', label: t('players.warn'), icon: TriangleAlert, run: () => void d?.act('warn', go) },
          { key: 'message', label: t('players.message'), icon: MessageSquare, run: () => void d?.act('message', go) },
        ]
      : []),
    ...(perms.can('players.manage')
      ? [
          {
            key: 'team',
            label: t('players.team'),
            icon: ArrowLeftRight,
            apart: true,
            run: () => void d?.act('team', go),
          },
          {
            key: 'spectate',
            label: go.spectator ? t('players.unspectate') : t('players.spectate'),
            icon: go.spectator ? Eye : EyeOff,
            run: () => void d?.act(go.spectator ? 'unspectate' : 'spectate', go),
          },
        ]
      : []),
    ...(!p.bot && !p.admin && perms.can('console.run')
      ? [
          {
            key: 'makeadmin',
            label: t('players.makeAdmin'),
            icon: ShieldPlus,
            apart: true,
            run: () => void d?.act('makeadmin', go),
          },
        ]
      : []),
    ...(!p.bot && p.admin && perms.can('players.kick')
      ? [
          {
            key: 'revokeadmin',
            label: t('players.revokeAdmin'),
            icon: ShieldOff,
            danger: true,
            apart: true,
            run: () => void d?.act('revokeadmin', go),
          },
        ]
      : []),
    ...(perms.can('players.ban')
      ? [
          {
            key: 'ban',
            label: t('players.ban'),
            icon: BanIcon,
            danger: true,
            apart: true,
            disabled: p.bot,
            run: () => d?.show('ban', go),
          },
        ]
      : []),
    ...(perms.can('players.manage')
      ? [
          {
            key: 'kill',
            label: t('players.kill'),
            icon: Skull,
            danger: true,
            apart: !perms.can('players.ban'),
            run: () => void d?.act('kill', go),
          },
        ]
      : []),
  ]
}
/** Not twice: a double click on "change team" would change nothing. While one is on its way the buttons wait, but keep the focus. */
const paneRun = (e: MouseEvent, p: Player, m: MenuItem) => {
  if (e.detail < 2 && !dlg.value?.busyWith(p.id)) m.run()
}

const canBulk = computed(() =>
  ['players.kick', 'players.mute', 'players.ban', 'players.message', 'players.manage'].some(perms.can),
)
const each = (kind: BulkKind, label: string, who: (p: Player) => boolean = () => true) =>
  bulk.value?.show(kind, label, chosen.value.filter(who).map(target))
const muted = (p: Player) => p.muted
const bulkMenu = computed<MenuItem[]>(() => [
  ...(perms.can('players.mute') && chosen.value.some(muted)
    ? [
        {
          key: 'unmute',
          label: t('players.unmute'),
          icon: Volume2,
          run: () => each('unmute', t('players.unmute'), muted),
        },
      ]
    : []),
  ...(perms.can('players.message')
    ? [
        { key: 'warn', label: t('players.warn'), icon: TriangleAlert, run: () => each('warn', t('players.warn')) },
        {
          key: 'message',
          label: t('players.message'),
          icon: MessageSquare,
          run: () => each('message', t('players.message')),
        },
      ]
    : []),
  ...(perms.can('players.manage')
    ? [
        {
          key: 'team',
          label: t('players.team'),
          icon: ArrowLeftRight,
          apart: true,
          run: () => each('team', t('players.team')),
        },
        ...(chosen.value.some((p) => p.team !== 'Spectator')
          ? [
              {
                key: 'spectate',
                label: t('players.spectate'),
                icon: EyeOff,
                run: () => each('spectate', t('players.spectate'), (p) => p.team !== 'Spectator'),
              },
            ]
          : []),
        ...(chosen.value.some((p) => p.team === 'Spectator')
          ? [
              {
                key: 'unspectate',
                label: t('players.unspectate'),
                icon: Eye,
                run: () => each('unspectate', t('players.unspectate'), (p) => p.team === 'Spectator'),
              },
            ]
          : []),
        {
          key: 'kill',
          label: t('players.kill'),
          icon: Skull,
          danger: true,
          apart: true,
          run: () => each('kill', t('players.kill')),
        },
      ]
    : []),
])
function onSettled(ids: string[]) {
  const ok = new Set(ids)
  setSelection(selectionOf([...selection.value.ids].filter((id) => !ok.has(id))))
}
function openMore(e: MouseEvent) {
  const b = e.currentTarget as HTMLElement
  void more.value?.show(
    bulkMenu.value,
    t('common.more'),
    t('bulk.selected', { n: chosen.value.length }),
    b.getBoundingClientRect(),
    b,
  )
}
</script>

<template>
  <ListTable
    id="players"
    ref="table"
    v-model:q="q"
    one-line
    :label="t('tabs.players')"
    :search-label="t('players.search')"
    :entries="entries"
    :known="known"
    :name-of="playerShown"
    :columns="columns"
    :sort="sort"
    :menu="actions"
    :selection="canBulk ? selection : undefined"
    :chosen="chosen.length"
    :empty="!online ? t('players.offline') : !all.length ? t('players.empty') : t('players.noMatch')"
    :gone="t('players.highlightGone')"
    :paging="{ page, size, total: list.length }"
    :to-page="toPage"
    :scope="ctx.id.value"
    open-as="player"
    :form="KEY_FORMS.player"
    :write="write"
    @search="onInput"
    @sort="onSort"
    @update:selection="setSelection"
    @clear="setSelection(NOTHING)"
    @page="setPage"
    @size="setSize"
  >
    <template #filters>
      <div class="dseg" role="group" :aria-label="t('players.teamCol')">
        <button type="button" :aria-pressed="team === 'all'" @click="setTeam('all')">
          {{ t('players.all') }} <span class="num">{{ all.length }}</span>
        </button>
        <button type="button" :aria-pressed="team === 'GDI'" @click="setTeam('GDI')">
          GDI <span class="num">{{ counts.GDI }}</span>
        </button>
        <button type="button" :aria-pressed="team === 'Nod'" @click="setTeam('Nod')">
          Nod <span class="num">{{ counts.Nod }}</span>
        </button>
      </div>
    </template>
    <template #bulk>
      <button
        v-if="perms.can('players.kick')"
        type="button"
        class="ctl"
        data-testid="bulk-kick"
        @click="each('kick', t('players.kick'))"
      >
        <LogOut :size="16" aria-hidden="true" />{{ t('players.kick') }}
      </button>
      <button
        v-if="perms.can('players.mute')"
        type="button"
        class="ctl"
        :disabled="chosen.every(muted)"
        data-testid="bulk-mute"
        @click="each('mute', t('players.mute'), (p) => !p.muted)"
      >
        <VolumeX :size="16" aria-hidden="true" />{{ t('players.muteShort') }}
      </button>
      <button
        v-if="perms.can('players.ban')"
        type="button"
        class="ctl ctl-risk"
        :disabled="chosen.every((p) => p.bot)"
        data-testid="bulk-ban"
        @click="each('ban', t('players.ban'))"
      >
        <BanIcon :size="16" aria-hidden="true" />{{ t('players.ban') }}
      </button>
      <button
        v-if="bulkMenu.length"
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
    <template #cell="{ row: p, col }">
      <span v-if="col === 'name'" class="flex min-w-0 items-center gap-[6px]">
        <a
          :href="href(p)"
          tabindex="-1"
          class="max-w-[260px] truncate font-semibold text-text no-underline hover:underline"
          dir="auto"
          >{{ playerShown(p) }}</a
        >
        <span
          v-if="namesOf(p).length"
          class="flex flex-none items-center gap-[2px] font-semibold text-warn"
          role="img"
          :aria-label="t('find.names', { n: namesOf(p).length + 1 })"
          :title="`${t('find.aliases')} ${isoList(namesOf(p))}`"
          data-testid="other-names"
          ><Users :size="15" aria-hidden="true" /><span class="num">{{ namesOf(p).length + 1 }}</span></span
        >
        <span
          v-if="p.admin"
          class="flex-none text-accent-text"
          role="img"
          :aria-label="t('players.admin')"
          :title="t('players.admin')"
          ><ShieldCheck :size="16" aria-hidden="true"
        /></span>
        <span
          v-if="p.bot"
          class="flex-none text-muted"
          role="img"
          :aria-label="t('players.bot')"
          :title="t('players.bot')"
          ><Bot :size="16" aria-hidden="true"
        /></span>
        <span
          v-if="p.muted"
          class="flex-none text-warn"
          role="img"
          :aria-label="t('players.muted')"
          :title="t('players.muted')"
          ><VolumeX :size="16" aria-hidden="true"
        /></span>
      </span>
      <TeamBadge v-else-if="col === 'team'" :team="p.team" />
      <template v-else-if="col === 'score'">{{ fmtNumber(p.score) }}</template>
      <template v-else-if="col === 'kd'">{{ fmtKd(p) }}</template>
      <template v-else-if="col === 'ping'">{{ p.bot ? '–' : p.ping }}</template>
      <span v-else-if="col === 'ip'" class="[&_.mono]:!break-normal [&_.mono]:whitespace-nowrap"
        ><Sensitive :value="p.ip" kind="ip" :keyed="keyed(p, 'ip')"
      /></span>
      <template v-else-if="col === 'joined'">{{ fmtRelative(p.joinedAt) || '–' }}</template>
      <template v-else>{{ p[col] }}</template>
    </template>
    <template v-if="perms.can('players.kick')" #action="{ row: p, width }">
      <button
        v-if="width >= 800"
        type="button"
        tabindex="-1"
        class="ctl"
        data-testid="row-kick"
        @click="dlg?.show('kick', target(p))"
      >
        {{ t('players.kick') }}
      </button>
    </template>
    <template #pane="{ row: p }">
      <p class="m-0 flex flex-wrap items-center gap-[6px]">
        <TeamBadge :team="p.team" /><span v-if="p.admin" class="badge badge-accent"
          ><ShieldCheck :size="14" aria-hidden="true" />{{ t('players.admin') }}</span
        ><span v-if="p.bot" class="badge"><Bot :size="14" aria-hidden="true" />{{ t('players.bot') }}</span
        ><span v-if="p.muted" class="badge badge-warn"
          ><VolumeX :size="14" aria-hidden="true" />{{ t('players.muted') }}</span
        >
      </p>
      <dl class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[4px]">
        <dt class="text-muted">{{ t('players.score') }}</dt>
        <dd class="num m-0">{{ fmtNumber(p.score) }}</dd>
        <dt class="text-muted">K/D</dt>
        <dd class="num m-0">{{ fmtKd(p) }} ({{ p.kills }}/{{ p.deaths }})</dd>
        <dt class="text-muted">{{ t('players.ping') }}</dt>
        <dd class="num m-0">{{ p.bot ? '–' : iso(`${p.ping} ms`) }}</dd>
        <dt class="text-muted">{{ t('players.joined') }}</dt>
        <dd class="m-0">{{ fmtRelative(p.joinedAt) || '–' }}</dd>
        <template v-if="namesOf(p).length"
          ><dt class="text-muted">{{ t('find.aliases') }}</dt>
          <dd class="m-0 [overflow-wrap:anywhere]">{{ isoList(namesOf(p)) }}</dd></template
        >
      </dl>
      <section v-if="!p.bot">
        <h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('players.identity') }}</h3>
        <!-- an IP never breaks: an IPv6 is wider than the pane and scrolls in its line -->
        <IdList
          :o="p"
          class="[&>dd:first-of-type]:overflow-x-auto [&>dd:first-of-type_.mono]:!break-normal [&>dd:first-of-type_.mono]:whitespace-nowrap [&>dd:first-of-type_button]:!-outline-offset-2"
        />
      </section>
      <section v-if="actions(p).length">
        <h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('players.actions') }}</h3>
        <div class="flex flex-wrap gap-[8px]" @keydown="heldEnter($event) && $event.preventDefault()">
          <button
            v-for="m in actions(p)"
            :key="m.key"
            type="button"
            class="ctl"
            :class="m.danger ? 'ctl-risk' : ''"
            :disabled="m.disabled"
            :aria-disabled="dlg?.busyWith(p.id) || undefined"
            :data-testid="`pane-${m.key}`"
            @click="paneRun($event, p, m)"
          >
            <component :is="m.icon" :size="16" aria-hidden="true" />{{ bidiSafe(m.label) }}
          </button>
        </div>
      </section>
    </template>
    <template v-if="!perms.sees.value" #note
      ><p class="m-0 flex-[1_1_300px] text-muted" role="note" data-testid="no-identifiers">
        {{ t('privacy.noPermission') }}
      </p></template
    >
  </ListTable>
  <RowMenu ref="more" />
  <PlayerDialogs ref="dlg" @closed="table?.refocus()" />
  <BulkPlayers ref="bulk" @settled="onSettled" @closed="table?.refocus()" />
</template>
