<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowDown, ArrowUp, Ban as BanIcon, ChevronDown, ChevronRight, LogOut, X, MoreHorizontal, Search, ShieldCheck, Bot, Users, Volume2, VolumeX } from 'lucide-vue-next'
import { useServer } from '../../lib/serverContext'
import { useTableRoom } from '../../lib/useMedia'
import { fmtNumber, fmtRelative } from '../../lib/format'
import { api, type Player } from '../../api'
import TeamBadge from '../../components/TeamBadge.vue'
import Sensitive from '../../components/Sensitive.vue'
import { SORT_KEYS, fmtKd, loadSort, naturalDir, nextSort, saveSort, sortPlayers, type SortKey } from '../../lib/playerSort'
import PlayerDialogs from '../../components/PlayerDialogs.vue'
import { useServerPerms } from '../../lib/perms'
import { keyed } from '../../lib/keys'
import FilterSheet from '../../components/FilterSheet.vue'
import IdList from '../../components/IdList.vue'
import SearchField from '../../components/SearchField.vue'

const { t } = useI18n()
const ctx = useServer()
const perms = useServerPerms()
/** Is there anything in the "more" dialog for this player? Its admin entry: taking the rights back needs players.kick, giving them console.run. */
const anyMore = (p: { bot: boolean; admin: boolean }) => perms.can('players.message') || perms.can('players.manage') || (!p.bot && perms.can(p.admin ? 'players.kick' : 'console.run'))
const dlg = ref<InstanceType<typeof PlayerDialogs>>()
const wide = useTableRoom()
const q = ref('')
const team = ref<'all' | 'GDI' | 'Nod'>('all')
const expanded = ref(new Set<string>())

const route = useRoute()
const router = useRouter()
// ?player=<id> (from the chat, or a link): that player is highlighted, expanded and scrolled into view
const focusId = computed(() => (typeof route.query.player === 'string' ? route.query.player : ''))
const focused = computed(() => (focusId.value ? all.value.find((p) => p.id === focusId.value) : undefined))
const clearFocus = () => { const query = { ...route.query }; delete query.player; void router.replace({ query }) }
let scrolled = ''
async function reveal() {
  const id = focusId.value
  if (!id || scrolled === id || !focused.value) return
  scrolled = id
  q.value = ''; team.value = 'all'
  expanded.value = new Set(expanded.value).add(id)
  await nextTick()
  const reduce = matchMedia('(prefers-reduced-motion: reduce)').matches
  document.getElementById(`pl-row-${id}`)?.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' })
}
const all = computed(() => ctx.detail.value?.playerList ?? [])
/** Other names of the players' computers, by id and name (the game reuses ids): asked again when somebody joins or leaves or a hardware id becomes known. */
const others = ref<Record<string, string[]>>({})
const who = (p: { id: string; name: string }) => `${p.id}/${p.name}`
const namesOf = (p: Player) => others.value[who(p)] ?? []
let asked = 0
let askTimer: ReturnType<typeof setTimeout> | undefined
async function askNames(server: string) {
  const mine = ++asked
  const names = new Map(all.value.map((p) => [p.id, who(p)]))
  try {
    const r = await api.otherNames(server)
    if (mine === asked) others.value = Object.fromEntries(Object.entries(r).flatMap(([id, n]) => (names.has(id) ? [[names.get(id)!, n]] : [])))
  } catch { /* a hint only: the next change of the list asks again */ }
}
watch(() => [ctx.id.value, perms.can('history.view') ? all.value.filter((p) => p.hwid || p.keys?.hwid).map(who).sort().join('|') : ''] as const, ([server, players], old) => {
  clearTimeout(askTimer)
  if (server !== old?.[0] || !players) { asked++; others.value = {} }
  // a map change moves many players at once: one question for all of them
  if (players) askTimer = setTimeout(askNames, server === old?.[0] && old[1] ? 1500 : 0, server)
}, { immediate: true })
onBeforeUnmount(() => { clearTimeout(askTimer); asked++ })
const sort = ref(loadSort())
watch(sort, (v) => saveSort(v), { deep: true })
const ariaSort = (k: SortKey) => (sort.value.key === k ? (sort.value.dir === 'asc' ? 'ascending' : 'descending') : 'none')
const sortBy = (k: SortKey) => { sort.value = nextSort(sort.value, k) }
const pickKey = (k: SortKey) => { sort.value = { key: k, dir: naturalDir(k) } }
const COLS = computed(() => [
  { k: 'name' as SortKey, label: t('players.name'), first: true }, { k: 'team' as SortKey, label: t('players.teamCol') },
  { k: 'score' as SortKey, label: t('players.score'), right: true }, { k: 'kd' as SortKey, label: 'K/D', right: true },
  { k: 'kills' as SortKey, label: t('players.kills'), right: true, spare: true }, { k: 'deaths' as SortKey, label: t('players.deaths'), right: true, spare: true },
  { k: 'ping' as SortKey, label: t('players.ping'), right: true },
])
const flipDir = () => { sort.value = { ...sort.value, dir: sort.value.dir === 'asc' ? 'desc' : 'asc' } }
const list = computed(() => {
  const n = q.value.trim().toLowerCase()
  return sortPlayers(all.value.filter((p) => (team.value === 'all' || p.team === team.value) && (!n || p.name.toLowerCase().includes(n))), sort.value)
})
watch([focusId, focused, wide], () => { if (!focusId.value) scrolled = ''; void reveal() }, { immediate: true, flush: 'post' })
const counts = computed(() => ({ GDI: all.value.filter((p) => p.team === 'GDI').length, Nod: all.value.filter((p) => p.team === 'Nod').length }))
const toggle = (id: string) => { const s = new Set(expanded.value); s.has(id) ? s.delete(id) : s.add(id); expanded.value = s }
const stats = (p: Player) => [p.team, `${fmtNumber(p.score)} ${t('players.pts')}`, `${fmtKd(p)} K/D (${p.kills}/${p.deaths})`, p.bot ? '' : `${p.ping} ms`].filter(Boolean).join(' · ')
const byId = (id: string) => all.value.find((p) => p.id === id)
const tp = (p: Player) => ({ note: namesOf(p).length ? `${stats(p)} · ${t('find.aliases')} ${namesOf(p).join(', ')}` : stats(p), bot: p.bot, id: p.id, name: p.name, joinedAt: p.joinedAt, team: p.team, muted: p.muted, admin: p.admin, spectator: p.team === 'Spectator', hwid: p.hwid, steamId: p.steamId, uuid: p.uuid, ip: p.ip, keys: p.keys })
</script>

<template>
  <div>
    <!-- Phone: search and the filter sheet in one line -->
    <div v-if="!wide" class="mb-2 flex items-center gap-2">
      <SearchField id="pl-q" v-model="q" :label="t('players.search')" />
      <FilterSheet :count="team === 'all' ? 0 : 1" @clear="team = 'all'">
        <div class="seg" role="group" :aria-label="t('players.teamCol')">
          <button type="button" :aria-pressed="team === 'all'" @click="team = 'all'">{{ t('players.all') }} <span class="num">{{ all.length }}</span></button>
          <button type="button" :aria-pressed="team === 'GDI'" @click="team = 'GDI'">GDI <span class="num">{{ counts.GDI }}</span></button>
          <button type="button" :aria-pressed="team === 'Nod'" @click="team = 'Nod'">Nod <span class="num">{{ counts.Nod }}</span></button>
        </div>
        <div>
          <p id="pl-sort-l" class="list-head">{{ t('players.sortBy') }}</p>
          <div class="list" role="group" aria-labelledby="pl-sort-l">
            <button v-for="k in SORT_KEYS" :key="k" type="button" :class="sort.key === k ? 'row-on' : ''" class="row" :aria-pressed="sort.key === k" @click="sort.key === k ? flipDir() : pickKey(k)"><span :class="sort.key === k ? 'row-title' : ''">{{ t(`players.sort_${k}`) }}</span><span v-if="sort.key === k" class="row-end text-accent-text"><ArrowUp v-if="sort.dir === 'asc'" :size="18" :aria-label="t('players.sortAsc')" role="img" /><ArrowDown v-else :size="18" :aria-label="t('players.sortDesc')" role="img" /></span></button>
          </div>
        </div>
      </FilterSheet>
    </div>
    <div v-else class="mb-3 flex flex-wrap items-center gap-2">
      <div class="relative min-w-48 flex-1">
        <Search :size="18" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden="true" />
        <label class="sr-only" for="pl-q">{{ t('players.search') }}</label>
        <input id="pl-q" v-model="q" type="search" class="input !pl-10" autocomplete="off" :placeholder="t('players.search')" />
      </div>
      <div class="flex gap-2" role="group" :aria-label="t('players.teamCol')">
        <button type="button" class="chip" :aria-pressed="team === 'all'" @click="team = 'all'">{{ t('players.all') }} <span class="num">{{ all.length }}</span></button>
        <button type="button" class="chip" :aria-pressed="team === 'GDI'" @click="team = 'GDI'">GDI <span class="num">{{ counts.GDI }}</span></button>
        <button type="button" class="chip" :aria-pressed="team === 'Nod'" @click="team = 'Nod'">Nod <span class="num">{{ counts.Nod }}</span></button>
      </div>
    </div>
    <p v-if="!perms.sees.value" class="mb-3 mt-0 text-muted" role="note" data-testid="no-identifiers">{{ t('privacy.noPermission') }}</p>
    <div v-if="focusId && ctx.detail.value && ctx.summary.value?.state === 'online'" class="mb-3 flex items-center gap-2 rounded-xl px-3 py-1" :class="focused ? 'bg-surface-2' : 'border border-warn'" role="status" data-testid="player-focus">
      <span class="flex-1">{{ focused ? t('players.highlighted', { name: focused.name }) : t('players.highlightGone') }}</span>
      <button type="button" class="btn btn-ghost btn-icon" :aria-label="t('common.close')" @click="clearFocus"><X :size="18" aria-hidden="true" /></button>
    </div>
    <div v-if="!ctx.detail.value" class="grid gap-2" aria-busy="true"><div v-for="i in 5" :key="i" class="skeleton h-24" /></div>
    <div v-else-if="ctx.summary.value?.state !== 'online'" class="card p-8 text-center text-muted">{{ t('players.offline') }}</div>
    <div v-else-if="!all.length" class="card p-8 text-center text-muted">{{ t('players.empty') }}</div>
    <div v-else-if="!list.length" class="card p-8 text-center text-muted">{{ t('players.noMatch') }}</div>

    <!-- Phone / tablet: one row per player; a tap opens the actions and identifiers -->
    <ul v-else-if="!wide" class="list">
      <li v-for="p in list" :id="`pl-row-${p.id}`" :key="p.id" class="scroll-mt-28" :aria-current="p.id === focusId ? 'true' : undefined">
        <button type="button" class="row row-2" :class="[p.team === 'GDI' ? 'row-gdi' : p.team === 'Nod' ? 'row-nod' : 'row-spec', p.id === focusId ? 'row-mark' : '']" aria-haspopup="dialog" data-testid="player-row" @click="dlg?.show('quick', tp(p))">
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5"><span class="row-title truncate">{{ p.name }}</span>
              <span v-if="namesOf(p).length" class="flex flex-none items-center gap-0.5 text-sm font-semibold text-warn" role="img" :aria-label="t('find.names', { n: namesOf(p).length + 1 })" data-testid="other-names"><Users :size="15" aria-hidden="true" /><span class="num">{{ namesOf(p).length + 1 }}</span></span><ShieldCheck v-if="p.admin" :size="15" class="flex-none text-accent-text" role="img" :aria-label="t('players.admin')" /><Bot v-if="p.bot" :size="15" class="flex-none text-muted" role="img" :aria-label="t('players.bot')" /><VolumeX v-if="p.muted" :size="15" class="flex-none text-warn" role="img" :aria-label="t('players.muted')" /></span>
            <span class="row-sub num block truncate"><span :class="p.team === 'GDI' ? 'text-gdi' : p.team === 'Nod' ? 'text-nod' : ''">{{ p.team }}</span> · {{ fmtKd(p) }} K/D · {{ p.bot ? '–' : `${p.ping} ms` }}</span>
          </span>
          <span class="num flex-none font-semibold">{{ fmtNumber(p.score) }}</span><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true" />
        </button>
      </li>
    </ul>

    <!-- Desktop: table. Below 1480 px without kills and deaths (K/D stays) and with a mute button without text -->
    <div v-else class="card overflow-hidden">
      <table class="w-full border-collapse text-left">
        <thead class="bg-surface-2 text-muted"><tr>
          <th v-for="c in COLS" :key="c.k" scope="col" class="p-0 font-semibold" :class="c.spare ? 'max-[1479px]:hidden' : ''" :aria-sort="ariaSort(c.k)">
            <button type="button" class="flex min-h-11 w-full items-center gap-1 bg-transparent font-semibold hover:text-text" :class="[c.right ? 'justify-end' : '', c.first ? 'px-4' : 'px-2']" @click="sortBy(c.k)">
              {{ c.label }}<ArrowUp v-if="sort.key === c.k && sort.dir === 'asc'" :size="14" aria-hidden="true" /><ArrowDown v-else-if="sort.key === c.k" :size="14" aria-hidden="true" /><span v-else class="inline-block w-3.5" aria-hidden="true" />
            </button>
          </th>
          <th scope="col" class="px-2 font-semibold">IP</th><th scope="col" class="px-4 text-right font-semibold">{{ t('players.actions') }}</th>
        </tr></thead>
        <tbody>
          <template v-for="p in list" :key="p.id">
            <tr :id="`pl-row-${p.id}`" class="scroll-mt-20 border-t border-border hover:bg-surface-2" :class="[p.muted ? 'bg-[color-mix(in_srgb,var(--warn-text)_8%,transparent)]' : '', p.id === focusId ? 'outline outline-2 -outline-offset-2 outline-[var(--accent)] bg-surface-2' : '']" :aria-current="p.id === focusId ? 'true' : undefined">
              <th scope="row" class="px-4 py-1.5 font-bold">
                <button type="button" class="inline-flex items-center gap-1.5 bg-transparent font-bold" :aria-expanded="expanded.has(p.id)" :aria-label="t('players.identity')" @click="toggle(p.id)">
                  <ChevronDown :size="15" class="text-muted transition-transform" :class="expanded.has(p.id) ? 'rotate-180' : ''" aria-hidden="true" />{{ p.name }}
                </button>
                <span v-if="namesOf(p).length" class="badge badge-warn ml-2" :title="`${t('find.aliases')} ${namesOf(p).join(', ')}`" data-testid="other-names"><Users :size="14" aria-hidden="true" />{{ t('find.names', { n: namesOf(p).length + 1 }) }}</span>
                <span v-if="p.admin" class="badge badge-accent ml-2"><ShieldCheck :size="14" aria-hidden="true" />{{ t('players.admin') }}</span>
                <span v-if="p.bot" class="badge ml-2"><Bot :size="14" aria-hidden="true" />{{ t('players.bot') }}</span>
                <span v-if="p.muted" class="badge badge-warn ml-2"><VolumeX :size="14" aria-hidden="true" />{{ t('players.muted') }}</span>
              </th>
              <td class="px-2"><TeamBadge :team="p.team" /></td>
              <td class="num px-2 text-right">{{ fmtNumber(p.score) }}</td><td class="num px-2 text-right">{{ fmtKd(p) }}</td>
              <td class="num px-2 text-right max-[1479px]:hidden">{{ p.kills }}</td><td class="num px-2 text-right max-[1479px]:hidden">{{ p.deaths }}</td>
              <td class="num px-2 text-right">{{ p.bot ? '–' : p.ping }}</td>
              <td class="whitespace-nowrap px-2"><Sensitive :value="p.ip" kind="ip" :keyed="keyed(p, 'ip')" copy /></td>
              <td class="px-4 py-1"><div class="flex justify-end gap-1.5">
                <button v-if="perms.can('players.kick')" type="button" class="btn btn-sm" @click="dlg?.show('kick', tp(p))"><LogOut :size="16" aria-hidden="true" />{{ t('players.kick') }}</button>
                <button v-if="perms.can('players.ban')" type="button" class="btn btn-sm btn-outline-danger" :disabled="p.bot" @click="dlg?.show('ban', tp(p))"><BanIcon :size="16" aria-hidden="true" />{{ t('players.ban') }}</button>
                <button v-if="perms.can('players.mute')" type="button" class="btn btn-sm" :aria-label="p.muted ? t('players.unmute') : t('players.mute')" :title="p.muted ? t('players.unmute') : t('players.mute')" :class="p.muted ? '!border-warn !text-warn' : ''" @click="dlg?.toggleMute(tp(p))"><Volume2 v-if="p.muted" :size="16" aria-hidden="true" /><VolumeX v-else :size="16" aria-hidden="true" /><span class="max-[1479px]:hidden">{{ p.muted ? t('players.unmuteShort') : t('players.muteShort') }}</span></button>
                <button v-if="anyMore(p)" type="button" class="btn btn-sm btn-icon" :aria-label="t('players.more')" @click="dlg?.show('more', tp(p))"><MoreHorizontal :size="18" aria-hidden="true" /></button>
              </div></td>
            </tr>
            <tr v-if="expanded.has(p.id)" class="bg-surface-2">
              <td colspan="9" class="px-4 py-2"><p v-if="namesOf(p).length" class="mb-1 mt-0 break-words"><span class="text-muted">{{ t('find.aliases') }}</span> {{ namesOf(p).join(', ') }}</p><dl class="m-0 flex flex-wrap gap-x-8 gap-y-1">
                <div><dt class="inline text-muted">HWID </dt><dd class="m-0 inline"><Sensitive :value="p.hwid" kind="hwid" :keyed="keyed(p, 'hwid')" copy /></dd></div>
                <div><dt class="inline text-muted">UUID </dt><dd class="m-0 inline"><Sensitive :value="p.uuid" kind="uuid" :keyed="keyed(p, 'uuid')" copy /></dd></div>
                <div><dt class="inline text-muted">Steam </dt><dd class="m-0 inline"><Sensitive :value="p.steamId" kind="steam" :keyed="keyed(p, 'steamId')" copy /></dd></div>
                <div><dt class="inline text-muted">{{ t('players.joined') }}{{ ' ' }}</dt><dd class="m-0 inline">{{ fmtRelative(p.joinedAt) || '–' }}</dd></div>
              </dl></td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
    <PlayerDialogs ref="dlg">
      <template #identity="{ player }">
        <div v-if="byId(player.id) && !player.bot">
          <p class="list-head">{{ t('players.identity') }}</p>
          <IdList :o="player"><dt class="text-muted">{{ t('players.joined') }}</dt><dd class="m-0">{{ fmtRelative(byId(player.id)!.joinedAt) || '–' }}</dd></IdList>
        </div>
      </template>
    </PlayerDialogs>
  </div>
</template>
