<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe, searchText } from '../i18n/bidi'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Check, Plus, Search, Server } from 'lucide-vue-next'
import { useFleet } from '../stores/fleet'
import { useCrossing } from '../lib/crossing'
import { parseServerFilter, playersIn, type ServerStart } from '../lib/serverList'
import { fillScreen, useBareMain } from '../lib/page'
import { useWide } from '../lib/useMedia'
import { fmtNumber } from '../lib/format'
import type { ServerSummary } from '../api'
import StatePill from '../components/StatePill.vue'
import PlayerMeter from '../components/PlayerMeter.vue'
import ServerBadges from '../components/ServerBadges.vue'
import Dialog from '../components/Dialog.vue'
import ServerForm from '../components/ServerForm.vue'
import ServersTable from '../components/ServersTable.vue'
import { useAuth } from '../stores/auth'
import { usePrefs } from '../stores/prefs'
import MaskedText from '../components/MaskedText.vue'
import { useToasts } from '../stores/toast'
import PageHeader from '../components/PageHeader.vue'
import FilterSheet from '../components/FilterSheet.vue'
import SearchField from '../components/SearchField.vue'
import HelpTip from '../components/HelpTip.vue'
import { isLocalHost } from '../lib/localAddress'
import { isoList } from '../i18n'

const { t } = useI18n()
const location = window.location
const fleet = useFleet()
const router = useRouter()
const route = useRoute()
const toasts = useToasts()
const wide = useWide()
useBareMain(wide)

// below: the phone; the table of the desktop has its own (components/ServersTable.vue)
const LS = 'panel.fleet.'
const read = (k: string, d: string) => {
  try {
    return localStorage.getItem(LS + k) ?? d
  } catch {
    return d
  }
}
const q = ref('')
const online = ref(read('online', '0') === '1')
const offline = ref(false)
const hasPlayers = ref(read('hasPlayers', '0') === '1')
const outdated = ref(false)
const tag = ref(typeof route.query.tag === 'string' ? route.query.tag : '')
const sort = ref<'name' | 'players' | 'state' | 'fill'>(read('sort', 'name') as 'name')
watch([online, hasPlayers, sort], () => {
  try {
    localStorage.setItem(LS + 'online', online.value ? '1' : '0')
    localStorage.setItem(LS + 'hasPlayers', hasPlayers.value ? '1' : '0')
    localStorage.setItem(LS + 'sort', sort.value)
  } catch {
    /* ignore */
  }
})

const prefs = usePrefs()
const ORDER: Record<string, number> = { online: 0, connecting: 1, auth_failed: 2, offline: 3 }
const list = computed(() => {
  const needle = searchText(q.value.trim())
  let out = fleet.all.filter((s) => {
    if (
      needle &&
      ![s.name, s.map, prefs.privacy ? '' : s.host, s.serverName, ...s.tags].some((v) => searchText(v).includes(needle))
    )
      return false
    if (online.value && s.state !== 'online') return false
    if (offline.value && s.state === 'online') return false
    if (hasPlayers.value && s.players < 1) return false
    if (outdated.value && !s.updateAvailable) return false
    if (tag.value && !s.tags.includes(tag.value)) return false
    return true
  })
  const byName = (a: ServerSummary, b: ServerSummary) => a.name.localeCompare(b.name, undefined, { numeric: true })
  out = out
    .slice()
    .sort(
      sort.value === 'players'
        ? (a, b) => b.players - a.players || byName(a, b)
        : sort.value === 'state'
          ? (a, b) => ORDER[a.state]! - ORDER[b.state]! || byName(a, b)
          : sort.value === 'fill'
            ? (a, b) => b.players / (b.maxPlayers || 1) - a.players / (a.maxPlayers || 1) || byName(a, b)
            : byName,
    )
  return out
})
// the table and this list hand their search and filters to each other
const table = ref<InstanceType<typeof ServersTable>>()
const { start } = useCrossing<ServerStart>(wide, {
  give: () => ({
    q: q.value,
    filter: {
      state: online.value ? 'online' : offline.value ? 'offline' : 'all',
      players: hasPlayers.value,
      update: outdated.value,
      tag: tag.value,
    },
  }),
  take: () => {
    const f = parseServerFilter(route.query)
    q.value = table.value?.text() ?? q.value
    online.value = f.state === 'online'
    offline.value = f.state === 'offline'
    hasPlayers.value = f.players
    outdated.value = f.update
    tag.value = f.tag
  },
})
const filtered = computed(
  () => !!(q.value || online.value || offline.value || hasPlayers.value || outdated.value || tag.value),
)
function clear() {
  q.value = ''
  online.value = offline.value = hasPlayers.value = outdated.value = false
  tag.value = ''
}
const narrowed = computed(
  () => [online.value || offline.value, hasPlayers.value, outdated.value, !!tag.value].filter(Boolean).length,
)
const SORTS = [
  ['name', 'fleet.sortName'],
  ['players', 'fleet.sortPlayers'],
  ['fill', 'fleet.sortFill'],
  ['state', 'fleet.sortState'],
] as const
const setState = (v: 'all' | 'on' | 'off') => {
  online.value = v === 'on'
  offline.value = v === 'off'
}

const auth = useAuth()
const adding = ref(false)
async function saved(s: ServerSummary) {
  await auth.ensureServers([s.id]) // first, so that the new page opens with all its tabs
  fleet.upsert(s)
  adding.value = false
  toasts.ok(t('fleet.added', { name: s.name }))
  void router.push(`/servers/${s.id}`)
}
</script>

<template>
  <section :class="fillScreen ? 'flex min-h-0 flex-auto flex-col' : ''">
    <PageHeader
      dense
      :title="t('nav.fleet')"
      :action="
        auth.canGlobal('servers.create') && !(fleet.loaded && !fleet.totals.servers) ? t('fleet.add') : undefined
      "
      :icon="Plus"
      testid="add-server"
      @action="adding = true"
    >
      <p v-if="fleet.loaded && fleet.totals.servers" class="num m-0 truncate text-muted" data-testid="fleet-totals">
        <strong class="text-text">{{ fleet.totals.online }}/{{ fleet.totals.servers }}</strong>
        {{ t('fleet.fOnline') }} · <strong class="text-text">{{ fmtNumber(fleet.totals.players) }}</strong>
        {{ t('fleet.colPlayers')
        }}<template v-if="fleet.totals.outdated">
          · <strong class="text-warn">{{ fleet.totals.outdated }}</strong> {{ t('fleet.statOutdated') }}</template
        >
      </p>
    </PageHeader>

    <ServersTable v-if="wide && (!fleet.loaded || fleet.totals.servers)" ref="table" :start="start" />

    <!-- Phone: search and filters in one line, the totals as one line of text -->
    <template v-if="!wide">
      <div
        class="sticky top-[calc(2.75rem+env(safe-area-inset-top))] z-20 -mx-3 -mt-3 flex items-center gap-2 bg-bg/95 px-3 py-2 backdrop-blur"
      >
        <SearchField id="fleet-q" v-model="q" :label="t('fleet.search')" />
        <FilterSheet :count="narrowed" @clear="clear">
          <div class="seg" role="group" :aria-label="t('fleet.colStatus')">
            <button type="button" :aria-pressed="!online && !offline" @click="setState('all')">
              {{ t('players.all') }}
            </button>
            <button type="button" :aria-pressed="online" @click="setState('on')">{{ t('fleet.fOnline') }}</button>
            <button type="button" :aria-pressed="offline" @click="setState('off')">{{ t('fleet.fOffline') }}</button>
          </div>
          <div class="list">
            <label class="row"
              ><input v-model="hasPlayers" type="checkbox" class="h-5 w-5 flex-none accent-[var(--accent)]" /><span
                class="row-title"
                >{{ t('fleet.fPlayers') }}</span
              ></label
            >
            <label class="row"
              ><input v-model="outdated" type="checkbox" class="h-5 w-5 flex-none accent-[var(--accent)]" /><span
                class="row-title"
                >{{ t('fleet.fUpdate') }}</span
              ><span v-if="fleet.totals.outdated" class="num row-end">{{ fleet.totals.outdated }}</span></label
            >
          </div>
          <div v-if="fleet.tags.length">
            <label class="label" for="fleet-tag">{{ t('fleet.tag') }}</label>
            <select id="fleet-tag" v-model="tag" class="input">
              <option value="">{{ t('fleet.allTags') }}</option>
              <option v-for="x in fleet.tags" :key="x" :value="x">#{{ bidiSafe(x) }}</option>
            </select>
          </div>
          <div>
            <p id="fleet-sort-l" class="list-head">{{ t('fleet.sort') }}</p>
            <div class="list" role="group" aria-labelledby="fleet-sort-l">
              <button
                v-for="[k, label] in SORTS"
                :key="k"
                type="button"
                class="row"
                :class="sort === k ? 'row-on' : ''"
                :aria-pressed="sort === k"
                @click="sort = k"
              >
                <span :class="sort === k ? 'row-title' : ''">{{ t(label) }}</span><Check
                  v-if="sort === k"
                  :size="18"
                  class="row-end text-accent-text"
                  aria-hidden="true"
                />
              </button>
            </div>
          </div>
        </FilterSheet>
      </div>
      <p v-if="fleet.loaded && fleet.totals.servers" class="row-sub num mx-1 mb-1.5 mt-0" aria-live="polite">
        <template v-if="filtered">{{ t('fleet.shown', { n: list.length, total: fleet.totals.servers }) }}</template>
        <template v-else
          ><strong class="text-text">{{ fleet.totals.online }}/{{ fleet.totals.servers }}</strong>
          {{ t('fleet.fOnline') }} · <strong class="text-text">{{ fmtNumber(fleet.totals.players) }}</strong>
          {{ t('fleet.colPlayers')
          }}<template v-if="fleet.totals.outdated">
            ·
            <button
              type="button"
              class="bg-transparent p-0 text-warn underline underline-offset-2"
              @click="outdated = true"
            >
              <strong>{{ fleet.totals.outdated }}</strong> {{ t('fleet.statOutdated') }}
            </button></template
          ></template
        >
      </p>
    </template>

    <div v-if="!wide || (fleet.loaded && !fleet.totals.servers)" :class="wide ? 'px-6 pt-4' : ''">
      <!-- Loading -->
      <div v-if="!fleet.loaded" class="grid gap-2 md:grid-cols-2" aria-busy="true">
        <div v-for="i in 8" :key="i" class="skeleton h-[4.75rem]" />
      </div>

      <!-- Empty -->
      <div v-else-if="!fleet.totals.servers" class="card grid place-items-center gap-3 p-10 text-center">
        <Server :size="36" class="text-muted" aria-hidden="true" />
        <h2 class="text-lg font-bold">{{ t('fleet.emptyTitle') }}</h2>
        <p class="m-0 max-w-md text-muted">
          {{ auth.canGlobal('servers.create') ? t('fleet.emptyBody') : t('fleet.noAccess') }}
        </p>
        <button v-if="auth.canGlobal('servers.create')" type="button" class="btn btn-primary" @click="adding = true">
          <Plus :size="18" aria-hidden="true" />{{ t('fleet.add') }}
        </button>
        <div
          v-if="isLocalHost(location.hostname)"
          class="flex max-w-md flex-wrap items-center justify-center gap-x-1 text-muted"
          data-testid="phone-help"
        >
          <span>{{ t('menu.phoneHelpLabel') }}</span><HelpTip
            :label="t('menu.phoneHelpLabel')"
            :text="t('menu.phoneHelp')"
          />
        </div>
      </div>
      <div v-else-if="!list.length" class="card grid place-items-center gap-3 p-10 text-center">
        <Search :size="32" class="text-muted" aria-hidden="true" />
        <h2 class="text-lg font-bold">{{ t('fleet.noMatch') }}</h2>
        <button v-if="filtered" type="button" class="btn" @click="clear">{{ t('fleet.clearFilters') }}</button>
      </div>

      <!-- Rows -->
      <ul v-else class="list">
        <li v-for="s in list" :key="s.id" class="min-w-0 [content-visibility:auto] [contain-intrinsic-size:auto_54px]">
          <RouterLink :to="`/servers/${s.id}`" class="row row-2 min-w-0">
            <StatePill :state="s.state" compact />
            <span class="min-w-0 flex-1">
              <span class="row-title block truncate" :class="s.state === 'offline' ? 'text-muted' : ''" dir="auto">{{
                bidiSafe(s.name)
              }}</span>
              <span class="row-sub flex min-w-0 items-center gap-1.5"
                ><span class="shrink-[100000] truncate" dir="auto"
                  ><template v-if="s.state === 'online'"
                    >{{ bidiSafe(s.map) }}<MaskedText v-if="!s.map" plain :text="s.host" /></template
                  ><template v-else>{{ t(`state.${s.state}`) }}</template
                  ><template v-if="s.tags.length">
                    ·
                    {{
                      isoList(
                        s.tags.map((x) => `#${x}`),
                        ' ',
                      )
                    }}</template
                  ></span
                ><ServerBadges :s="s" hide-version
              /></span>
            </span>
            <PlayerMeter v-if="s.state === 'online'" :players="playersIn(s)" :max="s.maxPlayers" />
          </RouterLink>
        </li>
      </ul>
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
