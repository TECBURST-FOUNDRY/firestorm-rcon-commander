<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Fleet-wide player search over the history of every server, with a ban per person.
// Sessions that share a HWID, SteamID or UUID are one person; one ban covers the aliases. Without a search it lists the
// computers that played under more than one name, one entry per computer (the server counts and pages them).
import { bidiSafe } from '../i18n/bidi'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import IdList from './IdList.vue'
import SearchField from './SearchField.vue'
import { useWide } from '../lib/useMedia'
import { usePicked } from '../lib/usePicked'
import { Ban as BanIcon, ChevronRight, Search, UserSearch, Users, X } from 'lucide-vue-next'
import { api, type Session } from '../api'
import Pager from './Pager.vue'
import { usePaging } from '../lib/usePaging'
import { API_MAX_LIMIT, offsetOf, pageAfterLoad } from '../lib/paging'
import { errorMessage, iso, isoList } from '../i18n'
import { groupPeople, type Person } from '../lib/people'
import { searchesSensitive, searchTerm } from '../lib/searchTerm'
import { fmtRelative } from '../lib/format'
import { usePrefs } from '../stores/prefs'
import { useFleet } from '../stores/fleet'
import HistoryBanDialog from './HistoryBanDialog.vue'
import SearchNotices from './SearchNotices.vue'
import Sensitive from './Sensitive.vue'
import { keyed } from '../lib/keys'

const MIN = 2
/** Sessions fetched to group people (5 requests of 200); people are paged after grouping so nobody is split across pages. */
const SESSION_CAP = 1000
const SHOW_SERVERS = 3
const { t } = useI18n()
const wide = useWide()
const { item: picked, open: pickedOpen, then } = usePicked<Person>()
const prefs = usePrefs()
const fleet = useFleet()
const q = ref('')
const sessions = ref<Session[] | null>(null)
const sessionTotal = ref(0)
const found = ref(0)
/** Computers with several names among the matches of a search; more than API_MAX_LIMIT: not all their names were read. */
const computers = ref(0)
/** The list without a search: paged by the server, `total` computers. */
const start = ref(true)
const { page, size, setPage, setSize } = usePaging()
const error = ref('')
const busy = ref(false)
const dlg = ref<InstanceType<typeof HistoryBanDialog>>()
let timer: ReturnType<typeof setTimeout> | undefined
let run = 0

const term = computed(() => searchTerm(q.value))
// With privacy on, a query that looks like an IP/HWID/UUID is not sent: matches would leak what the mask hides.
const blocked = computed(() => prefs.privacy && searchesSensitive(q.value))
const people = computed(() => groupPeople(sessions.value ?? [], start.value ? 'computer' : 'person'))
const total = computed(() => (start.value ? sessionTotal.value : people.value.length))
const shownPeople = computed(() =>
  start.value
    ? people.value
    : people.value.slice(offsetOf(page.value, size.value), offsetOf(page.value, size.value) + size.value),
)
const serverName = (id: string) => fleet.byId(id)?.name ?? id

async function load() {
  if (blocked.value) return
  const mine = ++run
  busy.value = true
  error.value = ''
  try {
    if (term.value.length < MIN) {
      const res = await api.historyShared('', { limit: size.value, offset: offsetOf(page.value, size.value) })
      if (mine !== run) return
      start.value = true
      sessions.value = res.items
      sessionTotal.value = res.total
      const back = pageAfterLoad(page.value, res.total, size.value, people.value.length)
      if (back) void setPage(back, true)
      return
    }
    // the other names of the people found, which the search itself does not match
    const others = api
      .historyShared(term.value, { limit: API_MAX_LIMIT, offset: 0 })
      .catch(() => ({ items: [] as Session[], total: 0 })) // an extra: the search stands without it
    const first = await api.historyAll(term.value, { limit: API_MAX_LIMIT, offset: 0 })
    const want = Math.min(first.total, SESSION_CAP)
    const rest = await Promise.all(
      Array.from({ length: Math.max(0, Math.ceil(want / API_MAX_LIMIT) - 1) }, (_, i) =>
        api.historyAll(term.value, { limit: API_MAX_LIMIT, offset: (i + 1) * API_MAX_LIMIT }),
      ),
    )
    if (mine !== run) return
    const hits = [...first.items, ...rest.flatMap((x) => x.items)]
    start.value = false
    found.value = hits.length
    sessionTotal.value = first.total
    computers.value = 0
    sessions.value = hits
    busy.value = false
    const more = await others
    if (mine !== run) return
    computers.value = more.total
    if (more.items.length) sessions.value = [...hits, ...more.items] // groupPeople drops the copies
    const back = pageAfterLoad(page.value, people.value.length, size.value, shownPeople.value.length)
    if (back) void setPage(back, true)
  } catch (e) {
    if (mine !== run) return
    error.value = errorMessage(e)
    if (start.value && term.value.length >= MIN) {
      start.value = false
      sessions.value = []
      sessionTotal.value = found.value = computers.value = 0
    } // not the list under a failed search
    sessions.value ??= []
  } finally {
    if (mine === run) busy.value = false
  }
}
// a new search starts on page 1; paging itself needs no new request (people are grouped from all fetched sessions)
watch([q, () => prefs.privacy], () => {
  clearTimeout(timer)
  if (start.value && sessions.value && !error.value && !busy.value && term.value.length < MIN) return // the list without a search stays
  if (page.value > 1) void setPage(1, true)
  timer = setTimeout(() => void load(), 250)
})
watch([page, size], () => {
  if (start.value && term.value.length < MIN) void load()
})
onMounted(load)
onBeforeUnmount(() => {
  clearTimeout(timer)
  run++
})

const ban = (p: Person) =>
  dlg.value?.show({
    name: p.name,
    hwid: p.hwid,
    steamId: p.steamId,
    uuid: p.uuid,
    ip: p.ip,
    serverId: p.sessions[0]!.serverId,
    online: p.online,
    keys: p.keys,
    sessionId: p.sessionId,
    aliasSessions: p.aliasSessions,
    aliasLeftOut: p.aliasLeftOut,
  })
</script>

<template>
  <div>
    <p v-if="wide && !start" class="mb-3 mt-0 text-muted">{{ t('find.intro') }}</p>
    <div v-if="!wide" class="mb-2 flex"><SearchField id="find-q" v-model="q" :label="t('find.search')" /></div>
    <div v-else class="relative mb-3">
      <Search
        :size="18"
        class="pointer-events-none absolute start-3 top-1/2 -translate-y-1/2 text-muted"
        aria-hidden="true"
      />
      <label class="sr-only" for="find-q">{{ t('find.search') }}</label>
      <input
        id="find-q"
        v-model="q"
        type="search"
        class="input !ps-10 !pe-10 [&::-webkit-search-cancel-button]:hidden"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        enterkeyhint="search"
        :placeholder="t('find.search')"
      />
      <button
        v-if="q"
        type="button"
        class="btn btn-ghost btn-icon absolute end-0 top-0"
        :aria-label="t('common.clear')"
        @click="q = ''"
      >
        <X :size="18" aria-hidden="true" />
      </button>
    </div>
    <p v-if="blocked" class="mb-3 mt-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p>
    <p v-if="error" class="field-error" role="alert">
      {{ error }} <button type="button" class="btn btn-sm ms-2" @click="load">{{ t('common.retry') }}</button>
    </p>

    <div v-if="start && sessions && !people.length" class="card grid place-items-center gap-2 p-10 text-center">
      <UserSearch :size="32" class="text-muted" aria-hidden="true" />
      <p class="m-0 text-muted">{{ t('find.start') }}</p>
    </div>
    <div v-else-if="!sessions && !error" class="grid gap-2 lg:grid-cols-2" aria-busy="true">
      <div v-for="i in 4" :key="i" class="skeleton h-40" />
    </div>
    <div v-else-if="!people.length" class="card p-8 text-center text-muted">{{ t('find.none') }}</div>
    <template v-else-if="sessions">
      <template v-if="start"
        ><h2 class="mb-1 mt-0 flex items-center gap-2 text-lg font-bold">
          <Users :size="18" class="flex-none text-accent-text" aria-hidden="true" />{{ t('find.sharedTitle') }}
          <span class="badge num">{{ sessionTotal }}</span>
        </h2>
        <p class="mb-3 mt-0 text-muted">{{ t('find.sharedHint') }} {{ t('find.sharedBan') }}</p></template
      >
      <SearchNotices v-if="!start" :shown="found" :total="sessionTotal" :computers="computers" />
      <Pager
        v-if="wide"
        class="mb-3"
        id-prefix="find"
        :page="page"
        :size="size"
        :total="total"
        :shown="shownPeople.length"
        :busy="busy"
        @update:page="setPage"
        @update:size="setSize"
      />
      <p class="sr-only" aria-live="polite">{{ t('find.count', { n: total }, total) }}</p>
      <ul v-if="!wide" class="list" :aria-busy="busy">
        <li v-for="p in shownPeople" :key="p.key" class="[content-visibility:auto] [contain-intrinsic-size:auto_54px]">
          <button type="button" class="row row-2" aria-haspopup="dialog" data-testid="person-row" @click="picked = p">
            <span class="min-w-0 flex-1"
              ><span class="row-title block truncate" dir="auto">{{ bidiSafe(p.name) }}</span
              ><span v-if="p.aliases.length" class="row-sub block truncate"
                >{{ t('find.aliases') }} {{ isoList(p.aliases) }}</span
              ><span v-else class="row-sub block truncate"
                >{{ p.online ? t('history.online') : t('find.lastSeen', { when: fmtRelative(p.lastSeen) }) }} ·
                {{ isoList(p.serverIds.map(serverName)) }}</span
              ></span
            >
            <span
              v-if="p.aliases.length"
              class="badge badge-warn flex-none"
              :aria-label="t('find.names', { n: p.aliases.length + 1 })"
              ><Users :size="14" aria-hidden="true" /><span class="num">{{ p.aliases.length + 1 }}</span></span
            ><span v-if="p.online" class="dot dot-online" aria-hidden="true" /><ChevronRight
              :size="18"
              class="flex-none text-muted"
              aria-hidden="true"
            />
          </button>
        </li>
      </ul>
      <ul v-else class="m-0 grid list-none grid-cols-1 gap-2 p-0 lg:grid-cols-2 2xl:grid-cols-3" :aria-busy="busy">
        <li
          v-for="p in shownPeople"
          :key="p.key"
          class="card flex flex-col gap-2 p-3.5 [content-visibility:auto] [contain-intrinsic-size:auto_220px]"
        >
          <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="min-w-0 flex-1 truncate text-base font-bold" dir="auto">{{ bidiSafe(p.name) }}</span>
            <span v-if="p.aliases.length" class="badge badge-warn"
              ><Users :size="14" aria-hidden="true" />{{ t('find.names', { n: p.aliases.length + 1 }) }}</span
            >
            <span v-if="p.online" class="badge badge-ok">{{ t('history.online') }}</span>
            <span v-else class="text-muted">{{ t('find.lastSeen', { when: fmtRelative(p.lastSeen) }) }}</span>
          </div>
          <p v-if="p.aliases.length" class="m-0 break-words text-muted">
            {{ t('find.aliases') }} <span class="text-text">{{ isoList(p.aliases.slice(0, 6)) }}</span><span
              v-if="p.aliases.length > 6"
            >
              {{ t('find.more', { n: p.aliases.length - 6 }) }}</span
            >
          </p>
          <div class="flex flex-wrap items-center gap-1.5">
            <span v-for="id in p.serverIds.slice(0, SHOW_SERVERS)" :key="id" class="badge" dir="auto">{{
              bidiSafe(serverName(id))
            }}</span>
            <span v-if="p.serverIds.length > SHOW_SERVERS" class="badge">{{
              t('find.more', { n: p.serverIds.length - SHOW_SERVERS })
            }}</span>
            <span v-if="!start" class="text-muted">{{
              t('find.sessions', { n: p.sessions.length }, p.sessions.length)
            }}</span>
          </div>
          <dl class="m-0 grid grid-cols-[3.4rem_1fr] gap-x-2 gap-y-0.5">
            <dt class="text-muted">IP</dt>
            <dd class="m-0"><Sensitive :value="p.ip" kind="ip" :keyed="keyed(p, 'ip')" copy /></dd>
            <dt class="text-muted">HWID</dt>
            <dd class="m-0"><Sensitive :value="p.hwid" kind="hwid" :keyed="keyed(p, 'hwid')" copy /></dd>
            <dt class="text-muted">UUID</dt>
            <dd class="m-0"><Sensitive :value="p.uuid" kind="uuid" :keyed="keyed(p, 'uuid')" copy /></dd>
            <dt class="text-muted">Steam</dt>
            <dd class="m-0"><Sensitive :value="p.steamId" kind="steam" :keyed="keyed(p, 'steamId')" copy /></dd>
          </dl>
          <button type="button" class="btn btn-outline-danger mt-auto w-full sm:w-auto sm:self-start" @click="ban(p)">
            <BanIcon :size="17" aria-hidden="true" />{{ t('players.ban')
            }}<span class="sr-only"> {{ bidiSafe(p.name) }}</span>
          </button>
        </li>
      </ul>
      <Pager
        class="mt-3"
        id-prefix="find-b"
        :page="page"
        :size="size"
        :total="total"
        :shown="shownPeople.length"
        :busy="busy"
        @update:page="setPage"
        @update:size="setSize"
      />
    </template>
    <Dialog
      v-model="pickedOpen"
      :title="iso(picked?.name ?? '')"
      :description="
        picked ? (picked.online ? t('history.online') : t('find.lastSeen', { when: fmtRelative(picked.lastSeen) })) : ''
      "
    >
      <div v-if="picked" class="grid gap-3">
        <p v-if="picked.aliases.length" class="m-0 break-words">
          <span class="text-muted">{{ t('find.aliases') }}</span> {{ isoList(picked.aliases) }}
        </p>
        <IdList :o="picked" />
        <p class="m-0 flex flex-wrap items-center gap-1.5">
          <span v-for="id in picked.serverIds" :key="id" class="badge" dir="auto">{{
            bidiSafe(serverName(id))
          }}</span><span v-if="!start" class="text-muted">{{
            t('find.sessions', { n: picked.sessions.length }, picked.sessions.length)
          }}</span>
        </p>
        <div class="list">
          <button type="button" class="row row-danger" @click="then(ban)">
            <BanIcon :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
              t('players.ban')
            }}</span
            ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
          </button>
        </div>
      </div>
    </Dialog>
    <HistoryBanDialog ref="dlg" />
  </div>
</template>
