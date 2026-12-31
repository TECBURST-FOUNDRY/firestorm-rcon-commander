<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The players of a server on the desktop: table, details beside it, one action for several. What is shown (search, team,
// order, page, selection, the open player) stands in the address, without any identifier (lib/urlState.ts).
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeftRight, Ban as BanIcon, Bot, Eye, EyeOff, LogOut, MessageSquare, MoreHorizontal, PanelRight, Search, ShieldCheck, ShieldOff, ShieldPlus, Skull, TriangleAlert, Users, Volume2, VolumeX, X } from 'lucide-vue-next'
import type { Player } from '../api'
import BulkPlayers, { type BulkKind } from './BulkPlayers.vue'
import DataTable from './DataTable.vue'
import DetailPane from './DetailPane.vue'
import IdList from './IdList.vue'
import Pager from './Pager.vue'
import PlayerDialogs from './PlayerDialogs.vue'
import RowMenu from './RowMenu.vue'
import Sensitive from './Sensitive.vue'
import TeamBadge from './TeamBadge.vue'
import { keepSelection, NOTHING, selectionOf, type Column, type MenuItem, type Selection } from '../lib/dataTable'
import { fmtNumber, fmtRelative } from '../lib/format'
import { keyed } from '../lib/keys'
import { useTableFill } from '../lib/page'
import { clampPage, DEFAULT_PAGE_SIZE, offsetOf, parsePage, parsePageSize } from '../lib/paging'
import { useServerPerms } from '../lib/perms'
import { filterPlayers, type PlayerList, type TeamFilter } from '../lib/playerList'
import { SORT_KEYS, fmtKd, loadSort, nextSort, saveSort, sortPlayers, type SortKey } from '../lib/playerSort'
import { useServer } from '../lib/serverContext'
import { useCommands } from '../lib/shortcuts'
import { fmtKeys, fmtSort, one, parseKey, parseKeys, parseSort, patched, shareable, useQueryWriter } from '../lib/urlState'
import { useFleet } from '../stores/fleet'

const props = defineProps<{ live: PlayerList }>()
const { all, counts, namesOf, byId, target } = props.live
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const ctx = useServer()
const fleet = useFleet()
const perms = useServerPerms()
const write = useQueryWriter()
const fill = useTableFill()
const table = ref<{ focusRow: (key?: string | null) => void; showRow: (key: string) => void }>()
const pane = ref<InstanceType<typeof DetailPane>>()
const dlg = ref<InstanceType<typeof PlayerDialogs>>()
const bulk = ref<InstanceType<typeof BulkPlayers>>()
const more = ref<InstanceType<typeof RowMenu>>()
const search = ref<HTMLInputElement>()

/* ---- What is shown ---- */
const team = computed<TeamFilter>(() => { const v = one(route.query.team); return v === 'GDI' || v === 'Nod' ? v : 'all' })
const setTeam = (v: TeamFilter) => write({ team: v === 'all' ? undefined : v, page: undefined }, { push: true })
// the address wins over what this browser remembers
const saved = ref(loadSort())
const sort = computed(() => parseSort<SortKey>(route.query.sort, SORT_KEYS) ?? saved.value)
function sortBy(k: SortKey) { const s = nextSort(sort.value, k); saved.value = s; saveSort(s); write({ sort: fmtSort(s), page: undefined }, { push: true }) }

// typing is written after a moment, in place; a text that could be an identifier is never written
const q = ref(shareable(one(route.query.q)))
let typing: ReturnType<typeof setTimeout> | undefined
function onSearch() { clearTimeout(typing); typing = setTimeout(() => { typing = undefined; write({ q: shareable(q.value) || undefined, page: undefined }) }, 200) }
watch(() => one(route.query.q), (v) => { if (!typing && shareable(v) !== shareable(q.value)) q.value = shareable(v) })
// a link somebody made by hand
if (one(route.query.q) && !q.value) write({ q: undefined })
onBeforeUnmount(() => clearTimeout(typing))

const list = computed(() => sortPlayers(filterPlayers(all.value, q.value, team.value), sort.value))
const size = ref((() => { try { return parsePageSize(localStorage.getItem('panel.pageSize.players')) } catch { return DEFAULT_PAGE_SIZE } })())
function setSize(n: number) { size.value = n; try { localStorage.setItem('panel.pageSize.players', String(n)) } catch { /* private mode */ } write({ page: undefined }) }
const page = computed(() => clampPage(parsePage(route.query.page), list.value.length, size.value))
const rows = computed(() => list.value.slice(offsetOf(page.value, size.value), offsetOf(page.value, size.value) + size.value))
const setPage = (n: number) => write({ page: n > 1 ? String(n) : undefined }, { push: true })
const online = computed(() => ctx.summary.value?.state === 'online')

const columns = computed<Column<SortKey | 'ip' | 'joined'>[]>(() => [
  { key: 'name', label: t('players.name'), sortable: true }, { key: 'team', label: t('players.teamCol'), sortable: true },
  { key: 'score', label: t('players.score'), sortable: true, end: true }, { key: 'kd', label: 'K/D', sortable: true, end: true },
  { key: 'kills', label: t('players.kills'), sortable: true, end: true, from: 1000 }, { key: 'deaths', label: t('players.deaths'), sortable: true, end: true, from: 1000 },
  { key: 'ping', label: t('players.ping'), sortable: true, end: true }, { key: 'ip', label: 'IP', from: all.value.some((p) => p.ip?.includes(':')) ? 860 : 720 /* an IPv6 is 130 px wider */ }, { key: 'joined', label: t('players.joined'), from: 1200 },
])
const onSort = (k: SortKey | 'ip' | 'joined') => { if (k !== 'ip' && k !== 'joined') sortBy(k) }

/* ---- Selection: by the player's number, dropped when that number is somebody else's or nobody's ---- */
const who = (p: Player) => `${p.name}\n${p.joinedAt ?? ''}`
const selection = ref<Selection>(NOTHING)
let known = new Map<string, string>()
const liveKeys = () => new Map(all.value.map((p) => [p.id, who(p)]))
const settled = computed(() => online.value && fleet.status === 'open' && all.value.length > 0)
function setSelection(s: Selection) {
  selection.value = s
  if (settled.value) known = keepSelection(s.ids, known, liveKeys()).known
  write({ sel: fmtKeys(s.ids) || undefined })
}
watch(() => fmtKeys(parseKeys(route.query.sel)), (v) => { if (v !== fmtKeys(selection.value.ids)) { known = new Map(); selection.value = selectionOf(parseKeys(v)) } }, { immediate: true })
watch([all, settled], () => {
  if (!settled.value || !selection.value.ids.size) return
  const kept = keepSelection(selection.value.ids, known, liveKeys())
  known = kept.known
  if (kept.ids.size === selection.value.ids.size) return
  const s = selection.value
  setSelection({ ids: kept.ids, anchor: s.anchor && kept.ids.has(s.anchor) ? s.anchor : null, base: new Set([...s.base].filter((id) => kept.ids.has(id))) })
}, { immediate: true })
/** Only who is in sight under the filter: nobody is kicked whom the list does not show. */
const chosen = computed(() => list.value.filter((p) => selection.value.ids.has(p.id)))
const clear = () => setSelection(NOTHING)

/* ---- The open player ---- */
const openId = computed(() => parseKey(route.query.player))
const seen = ref<{ id: string; name: string; who: string } | null>(null)
const opened = computed(() => { const p = openId.value ? byId(openId.value) : undefined; return p && (seen.value?.id !== p.id || seen.value.who === who(p)) ? p : undefined })
let mine = ''
function open(id: string, focus: boolean) {
  mine = id
  // the first one is a step ("back" closes it), going on to the next one is not
  write({ player: id }, { push: !openId.value })
  if (focus) void waitFor(() => !!pane.value && openId.value === id).then(() => pane.value?.focus())
}
async function waitFor(ok: () => boolean) { for (let i = 0; i < 20 && !ok(); i++) await new Promise((r) => setTimeout(r, 10)); await nextTick() }
function close() { const id = openId.value; write({ player: undefined }); table.value?.focusRow(id && rows.value.some((p) => p.id === id) ? id : undefined) }
watch([openId, () => (openId.value ? byId(openId.value) : undefined)], ([id, p]) => {
  if (!id) { seen.value = null; mine = ''; return }
  if (!p || seen.value?.id === id) return
  seen.value = { id, name: p.name, who: who(p) }
  if (mine === id) return
  // from a link or the chat: go to the page the player is on
  mine = id
  const at = list.value.findIndex((x) => x.id === id)
  if (at < 0) return
  const n = Math.floor(at / size.value) + 1
  if (n !== page.value) write({ page: n > 1 ? String(n) : undefined })
  void waitFor(() => page.value === n && !!table.value).then(() => table.value?.showRow(id))
}, { immediate: true, flush: 'post' })
const href = (p: Player) => router.resolve({ path: route.path, query: patched(route.query, { player: p.id, sel: undefined, page: undefined }) }).href

// another server: numbers there belong to other players
watch(ctx.id, () => { clearTimeout(typing); typing = undefined; known = new Map(); seen.value = null; mine = ''; selection.value = selectionOf(parseKeys(route.query.sel)); q.value = shareable(one(route.query.q)) }, { flush: 'sync' })

/** Escape: the details first, then the selection. */
function onEsc(e: KeyboardEvent) {
  if (e.defaultPrevented || (e.target as HTMLElement).closest('input[type=search], [popover]')) return
  if (openId.value) { e.preventDefault(); close() } else if (selection.value.ids.size) { e.preventDefault(); clear() }
}

/* ---- Actions: each only with its permission on this server (the server checks again) ---- */
function actions(p: Player): MenuItem[] {
  const d = dlg.value
  const go = target(p)
  return [
    ...(perms.can('players.kick') ? [{ key: 'kick', label: t('players.kick'), icon: LogOut, run: () => d?.show('kick', go) }] : []),
    ...(perms.can('players.mute') ? [{ key: 'mute', label: p.muted ? t('players.unmute') : t('players.mute'), icon: p.muted ? Volume2 : VolumeX, run: () => void d?.toggleMute(go) }] : []),
    ...(perms.can('players.message') ? [
      { key: 'warn', label: t('players.warn'), icon: TriangleAlert, run: () => void d?.act('warn', go) },
      { key: 'message', label: t('players.message'), icon: MessageSquare, run: () => void d?.act('message', go) },
    ] : []),
    ...(perms.can('players.manage') ? [
      { key: 'team', label: t('players.team'), icon: ArrowLeftRight, apart: true, run: () => void d?.act('team', go) },
      { key: 'spectate', label: go.spectator ? t('players.unspectate') : t('players.spectate'), icon: go.spectator ? Eye : EyeOff, run: () => void d?.act(go.spectator ? 'unspectate' : 'spectate', go) },
    ] : []),
    ...(!p.bot && !p.admin && perms.can('console.run') ? [{ key: 'makeadmin', label: t('players.makeAdmin'), icon: ShieldPlus, apart: true, run: () => void d?.act('makeadmin', go) }] : []),
    ...(!p.bot && p.admin && perms.can('players.kick') ? [{ key: 'revokeadmin', label: t('players.revokeAdmin'), icon: ShieldOff, danger: true, apart: true, run: () => void d?.act('revokeadmin', go) }] : []),
    ...(perms.can('players.ban') ? [{ key: 'ban', label: t('players.ban'), icon: BanIcon, danger: true, apart: true, disabled: p.bot, run: () => d?.show('ban', go) }] : []),
    ...(perms.can('players.manage') ? [{ key: 'kill', label: t('players.kill'), icon: Skull, danger: true, apart: !perms.can('players.ban'), run: () => void d?.act('kill', go) }] : []),
  ]
}
const menu = (p: Player): MenuItem[] => [{ key: 'details', label: t('players.details'), icon: PanelRight, run: () => open(p.id, true) }, ...actions(p).map((m, i) => (i ? m : { ...m, apart: true }))]

const canBulk = computed(() => ['players.kick', 'players.mute', 'players.ban', 'players.message', 'players.manage'].some(perms.can))
const each = (kind: BulkKind, label: string, who: (p: Player) => boolean = () => true) => bulk.value?.show(kind, label, chosen.value.filter(who).map(target))
const muted = (p: Player) => p.muted
const bulkMenu = computed<MenuItem[]>(() => [
  ...(perms.can('players.mute') && chosen.value.some(muted) ? [{ key: 'unmute', label: t('players.unmute'), icon: Volume2, run: () => each('unmute', t('players.unmute'), muted) }] : []),
  ...(perms.can('players.message') ? [
    { key: 'warn', label: t('players.warn'), icon: TriangleAlert, run: () => each('warn', t('players.warn')) },
    { key: 'message', label: t('players.message'), icon: MessageSquare, run: () => each('message', t('players.message')) },
  ] : []),
  ...(perms.can('players.manage') ? [
    { key: 'team', label: t('players.team'), icon: ArrowLeftRight, apart: true, run: () => each('team', t('players.team')) },
    ...(chosen.value.some((p) => p.team !== 'Spectator') ? [{ key: 'spectate', label: t('players.spectate'), icon: EyeOff, run: () => each('spectate', t('players.spectate'), (p) => p.team !== 'Spectator') }] : []),
    ...(chosen.value.some((p) => p.team === 'Spectator') ? [{ key: 'unspectate', label: t('players.unspectate'), icon: Eye, run: () => each('unspectate', t('players.unspectate'), (p) => p.team === 'Spectator') }] : []),
    { key: 'kill', label: t('players.kill'), icon: Skull, danger: true, apart: true, run: () => each('kill', t('players.kill')) },
  ] : []),
])
function onSettled(ids: string[]) { const ok = new Set(ids); setSelection(selectionOf([...selection.value.ids].filter((id) => !ok.has(id)))) }
/** The buttons that opened the dialog are gone with the selection: the keyboard goes on in the table. */
const refocus = () => setTimeout(() => { if (document.activeElement === document.body) table.value?.focusRow() }, 50)
function openMore(e: MouseEvent) { const b = e.currentTarget as HTMLElement; void more.value?.show(bulkMenu.value, t('common.more'), b.getBoundingClientRect(), b) }

useCommands(() => [{ id: 'search', group: 'actions', label: t('players.search'), icon: Search, keys: '/', run: () => search.value?.focus() }])
</script>

<template>
  <div :class="fill ? 'flex min-h-0 flex-auto flex-col' : ''">
    <section class="px-4 pb-[8px] text-[14px]" :class="fill ? 'flex min-h-0 flex-auto flex-col' : ''" :aria-label="t('tabs.players')" @keydown.esc="onEsc">
      <div class="flex h-[36px] flex-none items-center gap-[8px]" data-testid="toolbar">
        <div class="relative w-[240px] flex-none">
          <Search :size="16" class="pointer-events-none absolute start-[10px] top-[8px] text-muted" aria-hidden="true" />
          <label class="sr-only" for="pl-q">{{ t('players.search') }}</label>
          <input id="pl-q" ref="search" v-model="q" type="search" class="fld w-full !ps-[32px]" autocomplete="off" :placeholder="t('players.search')" @input="onSearch" />
        </div>
        <div v-if="chosen.length" class="flex min-w-0 flex-1 items-center gap-[8px]" role="group" :aria-label="t('bulk.selected', { n: chosen.length })" data-testid="bulk-bar">
          <span class="num flex-none font-semibold" role="status">{{ t('bulk.selected', { n: chosen.length }) }}</span>
          <button v-if="perms.can('players.kick')" type="button" class="ctl" data-testid="bulk-kick" @click="each('kick', t('players.kick'))"><LogOut :size="16" aria-hidden="true" />{{ t('players.kick') }}</button>
          <button v-if="perms.can('players.mute')" type="button" class="ctl" :disabled="chosen.every(muted)" data-testid="bulk-mute" @click="each('mute', t('players.mute'), (p) => !p.muted)"><VolumeX :size="16" aria-hidden="true" />{{ t('players.muteShort') }}</button>
          <button v-if="perms.can('players.ban')" type="button" class="ctl ctl-risk" :disabled="chosen.every((p) => p.bot)" data-testid="bulk-ban" @click="each('ban', t('players.ban'))"><BanIcon :size="16" aria-hidden="true" />{{ t('players.ban') }}</button>
          <button v-if="bulkMenu.length" type="button" class="ctl ctl-icon" aria-haspopup="menu" :aria-label="t('players.more')" data-testid="bulk-more" @click="openMore"><MoreHorizontal :size="18" aria-hidden="true" /></button>
          <button type="button" class="ctl ctl-ghost ms-auto" data-testid="bulk-clear" @click="clear(); table?.focusRow()"><X :size="16" aria-hidden="true" />{{ t('bulk.clear') }}</button>
        </div>
        <div v-else class="dseg" role="group" :aria-label="t('players.teamCol')">
          <button type="button" :aria-pressed="team === 'all'" @click="setTeam('all')">{{ t('players.all') }} <span class="num">{{ all.length }}</span></button>
          <button type="button" :aria-pressed="team === 'GDI'" @click="setTeam('GDI')">GDI <span class="num">{{ counts.GDI }}</span></button>
          <button type="button" :aria-pressed="team === 'Nod'" @click="setTeam('Nod')">Nod <span class="num">{{ counts.Nod }}</span></button>
        </div>
      </div>

      <div class="flex items-stretch gap-[12px]" :class="fill ? 'min-h-0 flex-auto' : ''">
        <p v-if="ctx.detail.value && !list.length" class="m-0 flex-1 self-start rounded-lg border border-border bg-surface p-8 text-center text-muted" role="status">{{ !online ? t('players.offline') : !all.length ? t('players.empty') : t('players.noMatch') }}</p>
        <DataTable v-else ref="table" class="max-h-full min-w-0 flex-1 self-start" :label="t('tabs.players')" :rows="rows" :columns="columns" :row-key="(p: Player) => p.id" :row-name="(p: Player) => p.name" :sort="sort" :selection="canBulk ? selection : undefined" :open-key="opened?.id" :menu="menu" :loading="!ctx.detail.value"
          @sort="onSort" @update:selection="setSelection" @open="open">
          <template #cell="{ row: p, col }">
            <span v-if="col === 'name'" class="flex min-w-0 items-center gap-[6px]">
              <a :href="href(p)" tabindex="-1" class="max-w-[260px] truncate font-semibold text-text no-underline hover:underline">{{ p.name }}</a>
              <span v-if="namesOf(p).length" class="flex flex-none items-center gap-[2px] font-semibold text-warn" role="img" :aria-label="t('find.names', { n: namesOf(p).length + 1 })" :title="`${t('find.aliases')} ${namesOf(p).join(', ')}`" data-testid="other-names"><Users :size="15" aria-hidden="true" /><span class="num">{{ namesOf(p).length + 1 }}</span></span>
              <span v-if="p.admin" class="flex-none text-accent-text" role="img" :aria-label="t('players.admin')" :title="t('players.admin')"><ShieldCheck :size="16" aria-hidden="true" /></span>
              <span v-if="p.bot" class="flex-none text-muted" role="img" :aria-label="t('players.bot')" :title="t('players.bot')"><Bot :size="16" aria-hidden="true" /></span>
              <span v-if="p.muted" class="flex-none text-warn" role="img" :aria-label="t('players.muted')" :title="t('players.muted')"><VolumeX :size="16" aria-hidden="true" /></span>
            </span>
            <TeamBadge v-else-if="col === 'team'" :team="p.team" />
            <template v-else-if="col === 'score'">{{ fmtNumber(p.score) }}</template>
            <template v-else-if="col === 'kd'">{{ fmtKd(p) }}</template>
            <template v-else-if="col === 'ping'">{{ p.bot ? '–' : p.ping }}</template>
            <span v-else-if="col === 'ip'" class="[&_.mono]:!break-normal [&_.mono]:whitespace-nowrap"><Sensitive :value="p.ip" kind="ip" :keyed="keyed(p, 'ip')" /></span>
            <template v-else-if="col === 'joined'">{{ fmtRelative(p.joinedAt) || '–' }}</template>
            <template v-else>{{ p[col] }}</template>
          </template>
          <template v-if="perms.can('players.kick')" #action="{ row: p, width }">
            <button v-if="width >= 800" type="button" tabindex="-1" class="ctl" data-testid="row-kick" @click="dlg?.show('kick', target(p))">{{ t('players.kick') }}</button>
          </template>
        </DataTable>

        <DetailPane v-if="openId && ctx.detail.value" ref="pane" :title="opened?.name ?? seen?.name ?? t('players.details')" @close="close">
          <template v-if="opened">
            <p class="m-0 flex flex-wrap items-center gap-[6px]"><TeamBadge :team="opened.team" /><span v-if="opened.admin" class="badge badge-accent"><ShieldCheck :size="14" aria-hidden="true" />{{ t('players.admin') }}</span><span v-if="opened.bot" class="badge"><Bot :size="14" aria-hidden="true" />{{ t('players.bot') }}</span><span v-if="opened.muted" class="badge badge-warn"><VolumeX :size="14" aria-hidden="true" />{{ t('players.muted') }}</span></p>
            <dl class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[4px]">
              <dt class="text-muted">{{ t('players.score') }}</dt><dd class="num m-0">{{ fmtNumber(opened.score) }}</dd>
              <dt class="text-muted">K/D</dt><dd class="num m-0">{{ fmtKd(opened) }} ({{ opened.kills }}/{{ opened.deaths }})</dd>
              <dt class="text-muted">{{ t('players.ping') }}</dt><dd class="num m-0">{{ opened.bot ? '–' : `${opened.ping} ms` }}</dd>
              <dt class="text-muted">{{ t('players.joined') }}</dt><dd class="m-0">{{ fmtRelative(opened.joinedAt) || '–' }}</dd>
              <template v-if="namesOf(opened).length"><dt class="text-muted">{{ t('find.aliases') }}</dt><dd class="m-0 [overflow-wrap:anywhere]">{{ namesOf(opened).join(', ') }}</dd></template>
            </dl>
            <section v-if="!opened.bot"><h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('players.identity') }}</h3>
              <!-- an IP never breaks: an IPv6 is wider than the pane and scrolls in its line -->
              <IdList :o="opened" class="[&>dd:first-of-type]:overflow-x-auto [&>dd:first-of-type_.mono]:!break-normal [&>dd:first-of-type_.mono]:whitespace-nowrap [&>dd:first-of-type_button]:!-outline-offset-2" />
            </section>
            <section v-if="actions(opened).length"><h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('players.actions') }}</h3>
              <div class="flex flex-wrap gap-[8px]"><button v-for="m in actions(opened)" :key="m.key" type="button" class="ctl" :class="m.danger ? 'ctl-risk' : ''" :disabled="m.disabled" :data-testid="`pane-${m.key}`" @click="m.run()"><component :is="m.icon" :size="16" aria-hidden="true" />{{ m.label }}</button></div>
            </section>
          </template>
          <p v-else class="m-0 text-muted" role="status" data-testid="player-gone">{{ t('players.highlightGone') }}</p>
        </DetailPane>
      </div>

      <div class="flex flex-none flex-wrap items-center gap-x-[16px] gap-y-[4px] pt-[8px]">
        <p v-if="!perms.sees.value" class="m-0 flex-[1_1_300px] text-muted" role="note" data-testid="no-identifiers">{{ t('privacy.noPermission') }}</p>
        <Pager v-if="list.length" class="flex-[1_0_520px]" :page="page" :size="size" :total="list.length" :shown="rows.length" id-prefix="players" dense @update:page="setPage" @update:size="setSize" />
      </div>
    </section>
    <RowMenu ref="more" />
    <PlayerDialogs ref="dlg" />
    <BulkPlayers ref="bulk" @settled="onSettled" @closed="refocus" />
  </div>
</template>
