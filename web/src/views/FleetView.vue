<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowUpCircle, Check, Plus, Search, Server, Users, X, Zap } from 'lucide-vue-next'
import { useFleet } from '../stores/fleet'
import { useTableRoom, useWide } from '../lib/useMedia'
import { fmtNumber } from '../lib/format'
import type { ServerSummary } from '../api'
import StatePill from '../components/StatePill.vue'
import PlayerMeter from '../components/PlayerMeter.vue'
import ServerBadges from '../components/ServerBadges.vue'
import Dialog from '../components/Dialog.vue'
import ServerForm from '../components/ServerForm.vue'
import { useAuth } from '../stores/auth'
import { usePrefs } from '../stores/prefs'
import MaskedText from '../components/MaskedText.vue'
import { useToasts } from '../stores/toast'
import PageHeader from '../components/PageHeader.vue'
import FilterSheet from '../components/FilterSheet.vue'
import SearchField from '../components/SearchField.vue'
import HelpTip from '../components/HelpTip.vue'
import { isLocalHost } from '../lib/localAddress'

const { t } = useI18n()
const location = window.location
const fleet = useFleet()
const router = useRouter()
const route = useRoute()
const toasts = useToasts()
const wide = useWide()
const tableRoom = useTableRoom()

const LS = 'panel.fleet.'
const read = (k: string, d: string) => { try { return localStorage.getItem(LS + k) ?? d } catch { return d } }
const q = ref('')
const online = ref(read('online', '0') === '1')
const offline = ref(false)
const hasPlayers = ref(read('hasPlayers', '0') === '1')
const outdated = ref(false)
const tag = ref(typeof route.query.tag === 'string' ? route.query.tag : '')
const sort = ref<'name' | 'players' | 'state' | 'fill'>(read('sort', 'name') as 'name')
watch([online, hasPlayers, sort], () => { try { localStorage.setItem(LS + 'online', online.value ? '1' : '0'); localStorage.setItem(LS + 'hasPlayers', hasPlayers.value ? '1' : '0'); localStorage.setItem(LS + 'sort', sort.value) } catch { /* ignore */ } })

const prefs = usePrefs()
const ORDER: Record<string, number> = { online: 0, connecting: 1, auth_failed: 2, offline: 3 }
const list = computed(() => {
  const needle = q.value.trim().toLowerCase()
  let out = fleet.all.filter((s) => {
    if (needle && ![s.name, s.map, prefs.privacy ? '' : s.host, s.serverName, ...s.tags].some((v) => v.toLowerCase().includes(needle))) return false
    if (online.value && s.state !== 'online') return false
    if (offline.value && s.state === 'online') return false
    if (hasPlayers.value && s.players < 1) return false
    if (outdated.value && !s.updateAvailable) return false
    if (tag.value && !s.tags.includes(tag.value)) return false
    return true
  })
  const byName = (a: ServerSummary, b: ServerSummary) => a.name.localeCompare(b.name, undefined, { numeric: true })
  out = out.slice().sort(sort.value === 'players' ? (a, b) => b.players - a.players || byName(a, b)
    : sort.value === 'state' ? (a, b) => ORDER[a.state]! - ORDER[b.state]! || byName(a, b)
    : sort.value === 'fill' ? (a, b) => b.players / (b.maxPlayers || 1) - a.players / (a.maxPlayers || 1) || byName(a, b)
    : byName)
  return out
})
const filtered = computed(() => !!(q.value || online.value || offline.value || hasPlayers.value || outdated.value || tag.value))
function clear() { q.value = ''; online.value = offline.value = hasPlayers.value = outdated.value = false; tag.value = '' }
const narrowed = computed(() => [online.value || offline.value, hasPlayers.value, outdated.value, !!tag.value].filter(Boolean).length)
const SORTS = [['name', 'fleet.sortName'], ['players', 'fleet.sortPlayers'], ['fill', 'fleet.sortFill'], ['state', 'fleet.sortState']] as const
const setState = (v: 'all' | 'on' | 'off') => { online.value = v === 'on'; offline.value = v === 'off' }
const open = (id: string) => router.push(`/servers/${id}`)

const auth = useAuth()
const adding = ref(false)
async function saved(s: ServerSummary) {
  await auth.ensureServers([s.id]) // first, so that the new page opens with all its tabs
  fleet.upsert(s); adding.value = false; toasts.ok(t('fleet.added', { name: s.name })); void router.push(`/servers/${s.id}`)
}
</script>

<template>
  <section>
    <PageHeader :title="t('nav.fleet')" :action="auth.canGlobal('servers.create') && !(fleet.loaded && !fleet.totals.servers) ? t('fleet.add') : undefined" :icon="Plus" testid="add-server" @action="adding = true" />

    <!-- Phone: search and filters in one line, the totals as one line of text -->
    <template v-if="!wide">
      <div class="sticky top-[calc(2.75rem+env(safe-area-inset-top))] z-20 -mx-3 -mt-3 flex items-center gap-2 bg-bg/95 px-3 py-2 backdrop-blur">
        <SearchField id="fleet-q" v-model="q" :label="t('fleet.search')" />
        <FilterSheet :count="narrowed" @clear="clear">
          <div class="seg" role="group" :aria-label="t('fleet.colStatus')">
            <button type="button" :aria-pressed="!online && !offline" @click="setState('all')">{{ t('players.all') }}</button>
            <button type="button" :aria-pressed="online" @click="setState('on')">{{ t('fleet.fOnline') }}</button>
            <button type="button" :aria-pressed="offline" @click="setState('off')">{{ t('fleet.fOffline') }}</button>
          </div>
          <div class="list">
            <label class="row"><input v-model="hasPlayers" type="checkbox" class="h-5 w-5 flex-none accent-[var(--accent)]" /><span class="row-title">{{ t('fleet.fPlayers') }}</span></label>
            <label class="row"><input v-model="outdated" type="checkbox" class="h-5 w-5 flex-none accent-[var(--accent)]" /><span class="row-title">{{ t('fleet.fUpdate') }}</span><span v-if="fleet.totals.outdated" class="num row-end">{{ fleet.totals.outdated }}</span></label>
          </div>
          <div v-if="fleet.tags.length">
            <label class="label" for="fleet-tag">{{ t('fleet.tag') }}</label>
            <select id="fleet-tag" v-model="tag" class="input"><option value="">{{ t('fleet.allTags') }}</option><option v-for="x in fleet.tags" :key="x" :value="x">#{{ x }}</option></select>
          </div>
          <div>
            <p id="fleet-sort-l" class="list-head">{{ t('fleet.sort') }}</p>
            <div class="list" role="group" aria-labelledby="fleet-sort-l">
              <button v-for="[k, label] in SORTS" :key="k" type="button" class="row" :class="sort === k ? 'row-on' : ''" :aria-pressed="sort === k" @click="sort = k"><span :class="sort === k ? 'row-title' : ''">{{ t(label) }}</span><Check v-if="sort === k" :size="18" class="row-end text-accent-text" aria-hidden="true" /></button>
            </div>
          </div>
        </FilterSheet>
      </div>
      <p v-if="fleet.loaded && fleet.totals.servers" class="row-sub num mx-1 mb-1.5 mt-0" aria-live="polite">
        <template v-if="filtered">{{ t('fleet.shown', { n: list.length, total: fleet.totals.servers }) }}</template>
        <template v-else><strong class="text-text">{{ fleet.totals.online }}/{{ fleet.totals.servers }}</strong> {{ t('fleet.fOnline') }} · <strong class="text-text">{{ fmtNumber(fleet.totals.players) }}</strong> {{ t('fleet.colPlayers') }}<template v-if="fleet.totals.outdated"> · <button type="button" class="bg-transparent p-0 text-warn underline underline-offset-2" @click="outdated = true"><strong>{{ fleet.totals.outdated }}</strong> {{ t('fleet.statOutdated') }}</button></template></template>
      </p>
    </template>

    <template v-else>
    <!-- Totals -->
    <div class="mb-4 grid grid-cols-3 gap-2 sm:gap-3" role="group" :aria-label="t('fleet.totals')">
      <div class="card min-w-0 p-3">
        <div class="flex items-center gap-1.5 text-muted [overflow-wrap:anywhere] hyphens-auto"><Server :size="16" aria-hidden="true" />{{ t('fleet.statServers') }}</div>
        <div class="num text-xl sm:text-2xl font-extrabold leading-tight">{{ fleet.totals.online }}<span class="text-base font-semibold text-muted">/{{ fleet.totals.servers }}</span></div>
      </div>
      <div class="card min-w-0 p-3">
        <div class="flex items-center gap-1.5 text-muted [overflow-wrap:anywhere] hyphens-auto"><Users :size="16" aria-hidden="true" />{{ t('fleet.statPlayers') }}</div>
        <div class="num text-xl sm:text-2xl font-extrabold leading-tight">{{ fmtNumber(fleet.totals.players) }}</div>
      </div>
      <button type="button" class="card min-w-0 p-3 text-left hover:bg-surface-2" :aria-pressed="outdated" @click="outdated = !outdated">
        <div class="flex items-center gap-1.5 text-muted [overflow-wrap:anywhere] hyphens-auto"><ArrowUpCircle :size="16" aria-hidden="true" />{{ t('fleet.statOutdated') }}</div>
        <div class="num text-xl sm:text-2xl font-extrabold leading-tight" :class="fleet.totals.outdated ? 'text-warn' : ''">{{ fleet.totals.outdated }}</div>
      </button>
    </div>

    <!-- Search + filters (sticky under the top bar) -->
    <div class="sticky top-14 z-20 -mx-6 mb-3 flex flex-col gap-2 bg-bg/95 px-6 pb-2 pt-1 backdrop-blur">
      <div class="flex gap-2">
        <div class="relative flex-1">
          <Search :size="18" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden="true" />
          <label class="sr-only" for="fleet-q">{{ t('fleet.search') }}</label>
          <input id="fleet-q" v-model="q" class="input !pl-10 !pr-10 [&::-webkit-search-cancel-button]:hidden" type="search" inputmode="search" enterkeyhint="search" autocomplete="off" :placeholder="t('fleet.search')" />
          <button v-if="q" type="button" class="btn btn-ghost btn-icon absolute right-0 top-0" :aria-label="t('common.clear')" @click="q = ''"><X :size="18" aria-hidden="true" /></button>
        </div>
        <label class="sr-only" for="fleet-sort">{{ t('fleet.sort') }}</label>
        <select id="fleet-sort" v-model="sort" class="input !w-auto max-w-[9.5rem]">
          <option value="name">{{ t('fleet.sortName') }}</option>
          <option value="players">{{ t('fleet.sortPlayers') }}</option>
          <option value="fill">{{ t('fleet.sortFill') }}</option>
          <option value="state">{{ t('fleet.sortState') }}</option>
        </select>
      </div>
      <div class="scroll-x flex items-center gap-2 py-0.5" role="group" :aria-label="t('fleet.filters')">
        <button type="button" class="chip" :aria-pressed="online" @click="online = !online; if (online) offline = false">{{ t('fleet.fOnline') }}</button>
        <button type="button" class="chip" :aria-pressed="offline" @click="offline = !offline; if (offline) online = false">{{ t('fleet.fOffline') }}</button>
        <button type="button" class="chip" :aria-pressed="hasPlayers" @click="hasPlayers = !hasPlayers"><Users :size="16" aria-hidden="true" />{{ t('fleet.fPlayers') }}</button>
        <button type="button" class="chip" :aria-pressed="outdated" @click="outdated = !outdated"><Zap :size="16" aria-hidden="true" />{{ t('fleet.fUpdate') }}</button>
        <template v-if="fleet.tags.length">
          <label class="sr-only" for="fleet-tag">{{ t('fleet.tag') }}</label>
          <select id="fleet-tag" v-model="tag" class="input !w-auto !rounded-full !font-semibold" :class="tag ? '!border-accent' : ''">
            <option value="">{{ t('fleet.allTags') }}</option>
            <option v-for="x in fleet.tags" :key="x" :value="x">#{{ x }}</option>
          </select>
        </template>
      </div>
      <p class="m-0 text-muted" aria-live="polite">{{ t('fleet.shown', { n: list.length, total: fleet.totals.servers }) }}</p>
    </div>

    </template>

    <!-- Loading -->
    <div v-if="!fleet.loaded" class="grid gap-2 md:grid-cols-2 lg:grid-cols-1" aria-busy="true">
      <div v-for="i in 8" :key="i" class="skeleton h-[4.75rem] lg:h-12" />
    </div>

    <!-- Empty -->
    <div v-else-if="!fleet.totals.servers" class="card grid place-items-center gap-3 p-10 text-center">
      <Server :size="36" class="text-muted" aria-hidden="true" />
      <h2 class="text-lg font-bold">{{ t('fleet.emptyTitle') }}</h2>
      <p class="m-0 max-w-md text-muted">{{ auth.canGlobal('servers.create') ? t('fleet.emptyBody') : t('fleet.noAccess') }}</p>
      <button v-if="auth.canGlobal('servers.create')" type="button" class="btn btn-primary" @click="adding = true"><Plus :size="18" aria-hidden="true" />{{ t('fleet.add') }}</button>
      <div v-if="isLocalHost(location.hostname)" class="flex max-w-md flex-wrap items-center justify-center gap-x-1 text-muted" data-testid="phone-help">
        <span>{{ t('menu.phoneHelpLabel') }}</span><HelpTip :label="t('menu.phoneHelpLabel')" :text="t('menu.phoneHelp')" />
      </div>
    </div>
    <div v-else-if="!list.length" class="card grid place-items-center gap-3 p-10 text-center">
      <Search :size="32" class="text-muted" aria-hidden="true" />
      <h2 class="text-lg font-bold">{{ t('fleet.noMatch') }}</h2>
      <button v-if="filtered" type="button" class="btn" @click="clear">{{ t('fleet.clearFilters') }}</button>
    </div>

    <!-- Rows (phone, tablet, narrow window) -->
    <ul v-else-if="!tableRoom" class="list">
      <li v-for="s in list" :key="s.id" class="min-w-0 [content-visibility:auto] [contain-intrinsic-size:auto_54px]">
        <RouterLink :to="`/servers/${s.id}`" class="row row-2 min-w-0">
          <StatePill :state="s.state" compact />
          <span class="min-w-0 flex-1">
            <span class="row-title block truncate" :class="s.state === 'offline' ? 'text-muted' : ''">{{ s.name }}</span>
            <span class="row-sub flex min-w-0 items-center gap-1.5"><span class="shrink-[100000] truncate"><template v-if="s.state === 'online'">{{ s.map }}<MaskedText v-if="!s.map" :text="s.host" /></template><template v-else>{{ t(`state.${s.state}`) }}</template><template v-if="s.tags.length"> · {{ s.tags.map((x) => `#${x}`).join(' ') }}</template></span><ServerBadges :s="s" hide-version /></span>
          </span>
          <PlayerMeter v-if="s.state === 'online'" :players="s.players" :max="s.maxPlayers" />
        </RouterLink>
      </li>
    </ul>

    <!-- Table (desktop) -->
    <div v-else class="card overflow-clip">
      <table class="w-full border-collapse text-left">
        <thead class="bg-surface-2 text-muted">
          <tr>
            <th scope="col" class="w-56 px-4 py-2.5 font-semibold">{{ t('fleet.colStatus') }}</th>
            <th scope="col" class="px-2 py-2.5 font-semibold">{{ t('fleet.colName') }}</th>
            <th scope="col" class="px-2 py-2.5 font-semibold">{{ t('fleet.colMap') }}</th>
            <th scope="col" class="px-2 py-2.5 font-semibold">{{ t('fleet.colPlayers') }}</th>
            <th scope="col" class="px-2 py-2.5 font-semibold">{{ t('fleet.colVersion') }}</th>
            <th scope="col" class="px-2 py-2.5 font-semibold">{{ t('fleet.colTags') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in list" :key="s.id" class="cursor-pointer border-t border-border hover:bg-surface-2" @click="open(s.id)">
            <td class="px-4 py-2"><StatePill :state="s.state" /></td>
            <th scope="row" class="px-2 py-2 font-bold"><RouterLink :to="`/servers/${s.id}`" class="text-text no-underline hover:underline" @click.stop>{{ s.name }}</RouterLink><span class="block text-muted font-normal mono"><MaskedText :text="s.host" /></span></th>
            <td class="whitespace-nowrap px-2 py-2">{{ s.map || '–' }}</td>
            <td class="px-2 py-2"><PlayerMeter v-if="s.state === 'online'" :players="s.players" :max="s.maxPlayers" /><span v-else class="text-muted">–</span></td>
            <td class="px-2 py-2"><span class="flex flex-wrap items-center gap-1.5"><ServerBadges :s="s" /></span></td>
            <td class="px-2 py-2"><span class="flex flex-wrap gap-1"><span v-for="x in s.tags" :key="x" class="badge">#{{ x }}</span></span></td>
          </tr>
        </tbody>
      </table>
    </div>

    <Dialog v-model="adding" :title="t('fleet.add')" :description="t('fleet.addIntro')">
      <ServerForm v-if="adding" id="server-form" mode="add" @saved="saved" />
      <template #footer>
        <button type="button" class="btn" @click="adding = false">{{ t('common.cancel') }}</button>
        <button type="submit" form="server-form" class="btn btn-primary">{{ t('fleet.addSubmit') }}</button>
      </template>
    </Dialog>
  </section>
</template>
