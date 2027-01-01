<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { playerShown } from '../../i18n/bidi'
import { computed, nextTick, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowDown, ArrowUp, ChevronRight, X, ShieldCheck, Bot, Users, VolumeX } from 'lucide-vue-next'
import { useServer } from '../../lib/serverContext'
import { useWide } from '../../lib/useMedia'
import { fmtNumber, fmtRelative } from '../../lib/format'
import { SORT_KEYS, fmtKd, loadSort, naturalDir, saveSort, sortPlayers, type SortKey } from '../../lib/playerSort'
import { filterPlayers, usePlayerList, type TeamFilter } from '../../lib/playerList'
import PlayerDialogs from '../../components/PlayerDialogs.vue'
import PlayersTable from '../../components/PlayersTable.vue'
import { useServerPerms } from '../../lib/perms'
import FilterSheet from '../../components/FilterSheet.vue'
import IdList from '../../components/IdList.vue'
import SearchField from '../../components/SearchField.vue'

const { t } = useI18n()
const ctx = useServer()
const perms = useServerPerms()
const dlg = ref<InstanceType<typeof PlayerDialogs>>()
const wide = useWide()
const live = usePlayerList()
const { all, counts, namesOf, byId, target: tp } = live

// below: the phone's list. The desktop's table keeps its own state, in the address (PlayersTable.vue)
const q = ref('')
const team = ref<TeamFilter>('all')

const route = useRoute()
const router = useRouter()
// ?player=<id> (from the chat, or a link): that player is highlighted and scrolled into view
const focusId = computed(() => (typeof route.query.player === 'string' ? route.query.player : ''))
const focused = computed(() => (focusId.value ? byId(focusId.value) : undefined))
const clearFocus = () => {
  const query = { ...route.query }
  delete query.player
  void router.replace({ query })
}
let scrolled = ''
async function reveal() {
  const id = focusId.value
  if (wide.value || !id || scrolled === id || !focused.value) return
  scrolled = id
  q.value = ''
  team.value = 'all'
  await nextTick()
  const reduce = matchMedia('(prefers-reduced-motion: reduce)').matches
  document.getElementById(`pl-row-${id}`)?.scrollIntoView({ block: 'center', behavior: reduce ? 'auto' : 'smooth' })
}
const sort = ref(loadSort())
watch(sort, (v) => saveSort(v), { deep: true })
watch(wide, (v) => {
  if (!v) sort.value = loadSort()
})
const pickKey = (k: SortKey) => {
  sort.value = { key: k, dir: naturalDir(k) }
}
const flipDir = () => {
  sort.value = { ...sort.value, dir: sort.value.dir === 'asc' ? 'desc' : 'asc' }
}
const list = computed(() => sortPlayers(filterPlayers(all.value, q.value, team.value), sort.value))
watch(
  [focusId, focused, wide],
  () => {
    if (!focusId.value) scrolled = ''
    void reveal()
  },
  { immediate: true, flush: 'post' },
)
</script>

<template>
  <PlayersTable v-if="wide" :live="live" />
  <div v-else>
    <!-- Phone: search and the filter sheet in one line -->
    <div class="mb-2 flex items-center gap-2">
      <SearchField id="pl-q" v-model="q" :label="t('players.search')" />
      <FilterSheet :count="team === 'all' ? 0 : 1" @clear="team = 'all'">
        <div class="seg" role="group" :aria-label="t('players.teamCol')">
          <button type="button" :aria-pressed="team === 'all'" @click="team = 'all'">
            {{ t('players.all') }} <span class="num">{{ all.length }}</span>
          </button>
          <button type="button" :aria-pressed="team === 'GDI'" @click="team = 'GDI'">
            GDI <span class="num">{{ counts.GDI }}</span>
          </button>
          <button type="button" :aria-pressed="team === 'Nod'" @click="team = 'Nod'">
            Nod <span class="num">{{ counts.Nod }}</span>
          </button>
        </div>
        <div>
          <p id="pl-sort-l" class="list-head">{{ t('players.sortBy') }}</p>
          <div class="list" role="group" aria-labelledby="pl-sort-l">
            <button
              v-for="k in SORT_KEYS"
              :key="k"
              type="button"
              :class="sort.key === k ? 'row-on' : ''"
              class="row"
              :aria-pressed="sort.key === k"
              @click="sort.key === k ? flipDir() : pickKey(k)"
            >
              <span :class="sort.key === k ? 'row-title' : ''">{{ t(`players.sort_${k}`) }}</span><span
                v-if="sort.key === k"
                class="row-end text-accent-text"
                ><ArrowUp
                  v-if="sort.dir === 'asc'"
                  :size="18"
                  :aria-label="t('players.sortAsc')"
                  role="img" /><ArrowDown v-else :size="18" :aria-label="t('players.sortDesc')" role="img"
              /></span>
            </button>
          </div>
        </div>
      </FilterSheet>
    </div>
    <p v-if="!perms.sees.value" class="mb-3 mt-0 text-muted" role="note" data-testid="no-identifiers">
      {{ t('privacy.noPermission') }}
    </p>
    <div
      v-if="focusId && ctx.detail.value && ctx.summary.value?.state === 'online'"
      class="mb-3 flex items-center gap-2 rounded-xl px-3 py-1"
      :class="focused ? 'bg-surface-2' : 'border border-warn'"
      role="status"
      data-testid="player-focus"
    >
      <span class="flex-1">{{
        focused ? t('players.highlighted', { name: playerShown(focused) }) : t('players.highlightGone')
      }}</span>
      <button type="button" class="btn btn-ghost btn-icon" :aria-label="t('common.close')" @click="clearFocus">
        <X :size="18" aria-hidden="true" />
      </button>
    </div>
    <div v-if="!ctx.detail.value" class="grid gap-2" aria-busy="true">
      <div v-for="i in 5" :key="i" class="skeleton h-24" />
    </div>
    <div v-else-if="ctx.summary.value?.state !== 'online'" class="card p-8 text-center text-muted">
      {{ t('players.offline') }}
    </div>
    <div v-else-if="!all.length" class="card p-8 text-center text-muted">{{ t('players.empty') }}</div>
    <div v-else-if="!list.length" class="card p-8 text-center text-muted">{{ t('players.noMatch') }}</div>

    <!-- One row per player; a tap opens the actions and identifiers -->
    <ul v-else class="list">
      <li
        v-for="p in list"
        :id="`pl-row-${p.id}`"
        :key="p.id"
        class="scroll-mt-28"
        :aria-current="p.id === focusId ? 'true' : undefined"
      >
        <button
          type="button"
          class="row row-2"
          :class="[
            p.team === 'GDI' ? 'row-gdi' : p.team === 'Nod' ? 'row-nod' : 'row-spec',
            p.id === focusId ? 'row-mark' : '',
          ]"
          aria-haspopup="dialog"
          data-testid="player-row"
          @click="dlg?.show('quick', tp(p))"
        >
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5"
              ><span class="row-title truncate" dir="auto">{{ playerShown(p) }}</span>
              <span
                v-if="namesOf(p).length"
                class="flex flex-none items-center gap-0.5 text-sm font-semibold text-warn"
                role="img"
                :aria-label="t('find.names', { n: namesOf(p).length + 1 })"
                data-testid="other-names"
                ><Users :size="15" aria-hidden="true" /><span class="num">{{ namesOf(p).length + 1 }}</span></span
              ><ShieldCheck
                v-if="p.admin"
                :size="15"
                class="flex-none text-accent-text"
                role="img"
                :aria-label="t('players.admin')" /><Bot
                v-if="p.bot"
                :size="15"
                class="flex-none text-muted"
                role="img"
                :aria-label="t('players.bot')" /><VolumeX
                v-if="p.muted"
                :size="15"
                class="flex-none text-warn"
                role="img"
                :aria-label="t('players.muted')"
            /></span>
            <span class="row-sub num block truncate"
              ><span :class="p.team === 'GDI' ? 'text-gdi' : p.team === 'Nod' ? 'text-nod' : ''">{{ p.team }}</span> ·
              <bdi>{{ fmtKd(p) }} K/D</bdi> · <bdi>{{ p.bot ? '–' : `${p.ping} ms` }}</bdi></span
            >
          </span>
          <span class="num flex-none font-semibold">{{ fmtNumber(p.score) }}</span><ChevronRight
            :size="18"
            class="flex-none text-muted"
            aria-hidden="true"
          />
        </button>
      </li>
    </ul>
    <PlayerDialogs ref="dlg">
      <template #identity="{ player }">
        <div v-if="byId(player.id) && !player.bot">
          <p class="list-head">{{ t('players.identity') }}</p>
          <IdList :o="player"
            ><dt class="text-muted">{{ t('players.joined') }}</dt>
            <dd class="m-0">{{ fmtRelative(byId(player.id)!.joinedAt) || '–' }}</dd></IdList
          >
        </div>
      </template>
    </PlayerDialogs>
  </div>
</template>
