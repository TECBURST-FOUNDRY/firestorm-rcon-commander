<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BanDetails from '../components/BanDetails.vue'
import FilterSheet from '../components/FilterSheet.vue'
import PageHeader from '../components/PageHeader.vue'
import SearchField from '../components/SearchField.vue'
import { useWide } from '../lib/useMedia'
import { usePicked } from '../lib/usePicked'
import { ChevronRight, Gavel, Plus, Search, Undo2, UserSearch, X } from 'lucide-vue-next'
import { useRoute, useRouter } from 'vue-router'
import { api, type Ban, type BanInput } from '../api'
import { errorMessage } from '../i18n'
import { containsSensitive } from '../lib/masker'
import { fmtDateTime, fmtNumber } from '../lib/format'
import { usePaging } from '../lib/usePaging'
import { offsetOf, pageAfterLoad } from '../lib/paging'
import Pager from '../components/Pager.vue'
import { usePrefs } from '../stores/prefs'
import { useFleet } from '../stores/fleet'
import { useToasts } from '../stores/toast'
import { useAuth } from '../stores/auth'
import type { BanReach } from '../api'
import ReachPicker from '../components/ReachPicker.vue'
import { gameReason } from '../lib/announce'
import AnnounceField from '../components/AnnounceField.vue'
import { useBanReach } from '../lib/banReach'
import Dialog from '../components/Dialog.vue'
import PlayerSearch from '../components/PlayerSearch.vue'
import MaskedText from '../components/MaskedText.vue'
import { confirm } from '../components/confirm'

const { t } = useI18n()
const wide = useWide()
const { item: picked, open: pickedOpen, then } = usePicked<Ban>()
const prefs = usePrefs()
const fleet = useFleet()
const auth = useAuth()
const toasts = useToasts()
const route = useRoute()
const router = useRouter()
// "Bans" and "Find player" share this page; the second one is `?view=find` so a link or reload keeps it
const view = computed<'bans' | 'find'>(() => (route.query.view === 'find' ? 'find' : 'bans'))
const setView = (v: 'bans' | 'find') => router.replace({ path: '/bans', query: v === 'find' ? { view: 'find' } : {} })
const q = ref('')
const filter = ref<'active' | 'inactive' | 'all'>('active')
const scopeSel = ref('') // '' any, '*' all servers only, otherwise a server id
const bans = ref<Ban[] | null>(null)
const total = ref(0)
const counts = ref({ active: 0, inactive: 0, all: 0 })
const loading = ref(false)
const error = ref('')
const adding = ref(false)
const { page, size, setPage, setSize } = usePaging()
let timer: ReturnType<typeof setTimeout> | undefined
let run = 0

const blocked = computed(() => prefs.privacy && containsSensitive(q.value))
const ACTIVE = { active: 'true', inactive: 'false', all: 'all' } as const
const args = (f: keyof typeof ACTIVE) => ({ q: q.value.trim() || undefined, active: ACTIVE[f], serverId: scopeSel.value || undefined })
async function load() {
  if (blocked.value || view.value !== 'bans') return // "Find player" shares the page and the ?page= of the URL
  const mine = ++run
  error.value = ''; loading.value = true
  try {
    const [r, c] = await Promise.all([
      api.bans({ ...args(filter.value), limit: size.value, offset: offsetOf(page.value, size.value) }),
      Promise.all((['active', 'inactive', 'all'] as const).map((f) => api.bans({ ...args(f), limit: 1 }))),
    ])
    if (mine !== run) return
    bans.value = r.items; total.value = r.total
    counts.value = { active: c[0].total, inactive: c[1].total, all: c[2].total }
    const back = pageAfterLoad(page.value, r.total, size.value, r.items.length)
    if (back) void setPage(back, true)
  } catch (e) { if (mine === run) { error.value = errorMessage(e); bans.value ??= [] } } finally { if (mine === run) loading.value = false }
}
// a new search or filter starts on page 1; a page or size change reloads at once
watch([q, () => prefs.privacy], () => { clearTimeout(timer); if (page.value > 1) void setPage(1, true); timer = setTimeout(load, 250) })
watch([filter, scopeSel], () => { clearTimeout(timer); if (page.value > 1) void setPage(1, true); void load() })
watch([page, size], () => { clearTimeout(timer); void load() })
watch(view, () => void load())
onMounted(load)

const status = (b: Ban) => (b.active ? 'active' : b.liftedAt ? 'lifted' : 'expired')
const list = computed(() => bans.value ?? [])
const scope = (b: Ban) => (b.reach === 'all' ? t('bans.allServers') : b.reach === 'tags' ? [...b.tags.map((x) => `#${x}`), ...(b.hiddenTags ? [t('find.more', { n: b.hiddenTags })] : [])].join(' ') : fleet.byId(b.serverId ?? '')?.name ?? b.serverId ?? '')

async function unban(b: Ban) {
  if (!(await confirm({ title: t('bans.unbanTitle', { name: b.name || t('bans.unnamed') }), body: t('bans.unbanBody'), confirmLabel: t('bans.unban') }))) return
  try { await api.unban(b.id); toasts.ok(t('bans.unbanned')); await load() } catch (e) { toasts.error(errorMessage(e)) }
}

// add ban
const f = reactive({ name: '', reason: '', ip: '', hwid: '', steamId: '', uuid: '', matchIp: false, serverId: '', reach: 'all' as BanReach, tags: [] as string[], duration: 0, announce: true })
// where a manual ban may reach: only what the account may ban on
const banServers = computed(() => fleet.all.filter((x) => auth.can('players.ban', x.id)))
const br = useBanReach()
const addCount = computed(() => br.count(f))
// identifier values may be typed only where the account may read them too (players.view_identifiers on the whole reach);
// elsewhere a ban is made from "Find player" or a player list, by session
const typedOk = computed(() => {
  const typed = auth.me?.ban.typed
  if (f.reach === 'all') return !!typed?.all
  if (f.reach === 'tags') return f.tags.length > 0 && f.tags.every((x) => typed?.tags.includes(x))
  return auth.can('players.view_identifiers', f.serverId)
})
const canType = computed(() => auth.canAny('players.ban') && auth.canAny('players.view_identifiers'))
const addErrors = ref<{ id: string; msg: string }[]>([])
const summary = ref<HTMLElement>()
const busy = ref(false)
const DUR = [{ v: 60, k: 'h1' }, { v: 1440, k: 'd1' }, { v: 10080, k: 'd7' }, { v: 43200, k: 'd30' }, { v: 0, k: 'perm' }] as const
function openAdd() { Object.assign(f, { name: '', reason: '', ip: '', hwid: '', steamId: '', uuid: '', matchIp: false, serverId: banServers.value[0]?.id ?? '', reach: br.defaultChoice().reach, tags: br.defaultChoice().tags, duration: 0, announce: true })
  // start where values may be typed (the default reach may be wider than the account's identifiers)
  if (!typedOk.value) Object.assign(f, { reach: 'server' as BanReach, tags: [], serverId: banServers.value.find((x) => auth.can('players.view_identifiers', x.id))?.id ?? f.serverId })
  addErrors.value = []; adding.value = true
}
async function submit() {
  const e: { id: string; msg: string }[] = []
  if (!f.reason.trim()) e.push({ id: 'b-reason', msg: t('bans.errReason') })
  if (!br.valid(f)) e.push({ id: 'b-reason', msg: t('reach.needTag') })
  if (!typedOk.value) e.push({ id: 'b-reason', msg: t('bans.typedNeedsPermission') })
  else if (!(f.ip.trim() || f.hwid.trim() || f.steamId.trim() || f.uuid.trim())) e.push({ id: 'b-hwid', msg: t('bans.errIdentifier') })
  addErrors.value = e
  if (e.length) { await Promise.resolve(); summary.value?.focus(); return }
  const body: BanInput = { name: f.name.trim() || undefined, reason: gameReason(f.reason, t), ip: f.ip.trim() || undefined, hwid: f.hwid.trim() || undefined, steamId: f.steamId.trim() || undefined, uuid: f.uuid.trim() || undefined, matchIp: f.matchIp, ...br.fields(f, f.serverId), durationMinutes: f.duration || undefined, announce: (auth.canAny('chat.send') && f.announce) || undefined }
  busy.value = true
  try { await api.createBan(body); adding.value = false; toasts.ok(t('bans.added')); await load() } catch (ex) { addErrors.value = [{ id: 'b-reason', msg: errorMessage(ex) }]; await Promise.resolve(); summary.value?.focus() } finally { busy.value = false }
}
const FILTERS = ['active', 'inactive', 'all'] as const
</script>

<template>
  <section>
    <PageHeader :title="t('nav.bans')" :action="view === 'bans' && canType ? t('bans.add') : undefined" :icon="Plus" testid="add-ban" @action="openAdd" />
    <div v-if="wide" class="mb-3 flex gap-2" role="group" :aria-label="t('bans.views')">
      <button type="button" class="chip" :aria-pressed="view === 'bans'" @click="setView('bans')"><Gavel :size="16" aria-hidden="true" />{{ t('bans.viewList') }}</button>
      <button type="button" class="chip" :aria-pressed="view === 'find'" data-testid="view-find" @click="setView('find')"><UserSearch :size="16" aria-hidden="true" />{{ t('find.title') }}</button>
    </div>
    <div v-else class="seg mb-2" role="group" :aria-label="t('bans.views')">
      <button type="button" :aria-pressed="view === 'bans'" @click="setView('bans')">{{ t('bans.viewList') }}</button>
      <button type="button" :aria-pressed="view === 'find'" data-testid="view-find" @click="setView('find')">{{ t('find.title') }}</button>
    </div>
    <PlayerSearch v-if="view === 'find'" />
    <template v-else>
    <div v-if="!wide" class="sticky top-[calc(2.75rem+env(safe-area-inset-top))] z-20 -mx-3 bg-bg/95 px-3 pb-2 pt-1 backdrop-blur">
      <div class="flex items-center gap-2">
        <SearchField id="ban-q" v-model="q" :label="t('bans.search')" />
        <FilterSheet :count="(filter === 'active' ? 0 : 1) + (scopeSel ? 1 : 0)" @clear="filter = 'active'; scopeSel = ''">
          <div class="list" role="group" :aria-label="t('fleet.colStatus')">
            <button v-for="x in FILTERS" :key="x" type="button" class="row" :class="filter === x ? 'row-on' : ''" :aria-pressed="filter === x" @click="filter = x"><span :class="filter === x ? 'row-title' : ''">{{ t(`bans.f_${x}`) }}</span><span class="num row-end">{{ fmtNumber(counts[x]) }}</span></button>
          </div>
          <div><label class="label" for="ban-scope">{{ t('bans.scopeFilter') }}</label>
            <select id="ban-scope" v-model="scopeSel" class="input"><option value="">{{ t('bans.scopeAny') }}</option><option value="*">{{ t('bans.allServers') }}</option><option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ s.name }}</option></select></div>
        </FilterSheet>
      </div>
      <p v-if="blocked" class="row-sub m-0 mt-1" role="status">{{ t('privacy.searchBlocked') }}</p>
    </div>
    <div v-else class="sticky top-14 z-20 -mx-6 mb-3 flex flex-col gap-2 bg-bg/95 px-6 pb-2 pt-1 backdrop-blur">
      <div class="relative">
        <Search :size="18" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden="true" />
        <label class="sr-only" for="ban-q">{{ t('bans.search') }}</label>
        <input id="ban-q" v-model="q" type="search" class="input !pl-10 !pr-10 [&::-webkit-search-cancel-button]:hidden" autocomplete="off" :placeholder="t('bans.search')" />
        <button v-if="q" type="button" class="btn btn-ghost btn-icon absolute right-0 top-0" :aria-label="t('common.clear')" @click="q = ''"><X :size="18" aria-hidden="true" /></button>
      </div>
      <div>
        <label class="sr-only" for="ban-scope">{{ t('bans.scopeFilter') }}</label>
        <select id="ban-scope" v-model="scopeSel" class="input sm:max-w-72"><option value="">{{ t('bans.scopeAny') }}</option><option value="*">{{ t('bans.allServers') }}</option><option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ s.name }}</option></select>
      </div>
      <div class="scroll-x flex gap-2" role="group" :aria-label="t('fleet.filters')">
        <button v-for="x in FILTERS" :key="x" type="button" class="chip" :aria-pressed="filter === x" @click="filter = x">{{ t(`bans.f_${x}`) }} <span class="num opacity-80">{{ fmtNumber(counts[x]) }}</span></button>
      </div>
      <p v-if="blocked" class="m-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p>
    </div>

    <p v-if="error" class="field-error" role="alert">{{ error }} <button type="button" class="btn btn-sm ml-2" @click="load">{{ t('common.retry') }}</button></p>
    <div v-if="!bans" class="grid gap-2 lg:grid-cols-2" aria-busy="true"><div v-for="i in 6" :key="i" class="skeleton h-32" /></div>
    <div v-else-if="!list.length" class="card grid place-items-center gap-2 p-10 text-center"><Gavel :size="32" class="text-muted" aria-hidden="true" /><p class="m-0 text-muted">{{ t('bans.empty') }}</p></div>
    <template v-else>
    <ul v-if="!wide" class="list">
      <li v-for="b in list" :key="b.id" class="[content-visibility:auto] [contain-intrinsic-size:auto_54px]">
        <button type="button" class="row row-2" aria-haspopup="dialog" data-testid="ban-row" @click="picked = b">
          <span class="min-w-0 flex-1"><span class="flex items-center gap-2"><span class="row-title truncate" :class="b.active ? '' : 'text-muted'">{{ b.name || t('bans.unnamed') }}</span><span v-if="!b.active" class="badge flex-none">{{ t(`bans.s_${status(b)}`) }}</span></span>
            <span class="row-sub block truncate"><MaskedText :text="b.reason" /> · {{ scope(b) }}</span></span>
          <span class="row-sub num flex-none">{{ b.expiresAt ? fmtDateTime(b.expiresAt).split(',')[0] : t('duration.perm') }}</span><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true" />
        </button>
      </li>
    </ul>
    <template v-else>
    <Pager class="mb-3" id-prefix="bans" :page="page" :size="size" :total="total" :shown="list.length" :busy="loading" @update:page="setPage" @update:size="setSize" />
    <ul class="m-0 grid list-none grid-cols-1 gap-2 p-0 lg:grid-cols-2 2xl:grid-cols-3">
      <li v-for="b in list" :key="b.id" class="card flex flex-col gap-2 p-3.5 [content-visibility:auto] [contain-intrinsic-size:auto_170px]" :class="status(b) !== 'active' ? 'opacity-80' : ''">
        <div class="flex items-center gap-2">
          <span class="min-w-0 flex-1 truncate text-base font-bold">{{ b.name || t('bans.unnamed') }}</span>
          <span class="badge" :class="status(b) === 'active' ? 'badge-danger' : status(b) === 'lifted' ? 'badge-info' : ''">{{ t(`bans.s_${status(b)}`) }}</span>
        </div>
        <p class="m-0 break-words"><MaskedText :text="b.reason" /></p>
        <BanDetails :b="b" :scope="scope(b)" />
        <button v-if="b.active && b.canLift" type="button" class="btn mt-auto self-start" @click="unban(b)"><Undo2 :size="18" aria-hidden="true" />{{ t('bans.unban') }}</button>
      </li>
    </ul>
    </template>
    <Pager class="mt-3" id-prefix="bans-b" :page="page" :size="size" :total="total" :shown="list.length" :busy="loading" @update:page="setPage" @update:size="setSize" />
    </template>

    <Dialog v-model="pickedOpen" :title="picked?.name || t('bans.unnamed')">
      <div v-if="picked" class="grid gap-3">
        <p class="m-0 break-words"><span class="badge mr-2" :class="picked.active ? 'badge-danger' : ''">{{ t(`bans.s_${status(picked)}`) }}</span><MaskedText :text="picked.reason" /></p>
        <BanDetails :b="picked" :scope="scope(picked)" />
        <div v-if="picked.active && picked.canLift" class="list"><button type="button" class="row" data-testid="ban-lift" @click="then(unban)"><Undo2 :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t('bans.unban') }}</span></button></div>
      </div>
    </Dialog>

    <Dialog v-model="adding" :title="t('bans.add')" :description="t('bans.addIntro')">
      <form id="add-ban" class="flex flex-col gap-4" novalidate autocomplete="off" @submit.prevent="submit">
        <div v-if="addErrors.length" ref="summary" tabindex="-1" role="alert" class="rounded-xl border border-danger-text p-3">
          <p class="m-0 font-bold text-danger-text">{{ t('common.fixErrors') }}</p>
          <ul class="m-0 mt-1 list-disc pl-5"><li v-for="e in addErrors" :key="e.id"><a :href="`#${e.id}`">{{ e.msg }}</a></li></ul>
        </div>
        <div><label class="label" for="b-name">{{ t('bans.name') }}</label><input id="b-name" v-model="f.name" class="input" autocomplete="off" /></div>
        <div><label class="label" for="b-reason">{{ t('players.reason') }}</label><input id="b-reason" v-model="f.reason" class="input" autocomplete="off" /></div>
        <p v-if="!typedOk" class="m-0 text-muted" role="note" data-testid="typed-locked">{{ t('bans.typedNeedsPermission') }}</p>
        <div v-if="typedOk" class="grid gap-4 sm:grid-cols-2">
          <div><label class="label" for="b-hwid">HWID</label><input id="b-hwid" v-model="f.hwid" class="input mono" autocomplete="off" spellcheck="false" autocapitalize="off" /></div>
          <div><label class="label" for="b-steam">SteamID</label><input id="b-steam" v-model="f.steamId" class="input mono" autocomplete="off" spellcheck="false" autocapitalize="off" /></div>
          <div><label class="label" for="b-uuid">UUID</label><input id="b-uuid" v-model="f.uuid" class="input mono" autocomplete="off" spellcheck="false" autocapitalize="off" /></div>
          <div><label class="label" for="b-ip">IP</label><input id="b-ip" v-model="f.ip" class="input mono" inputmode="decimal" autocomplete="off" spellcheck="false" /></div>
        </div>
        <p v-if="typedOk" class="hint !mt-[-.5rem]">{{ t('bans.identifierHint') }}</p>
        <label v-if="typedOk" class="check"><input v-model="f.matchIp" type="checkbox" />{{ t('players.matchIp') }}</label>
        <ReachPicker :options="f" :scope-count="addCount">
          <div v-if="f.reach === 'server'"><label class="label" for="b-scope">{{ t('reach.server') }}</label>
            <select id="b-scope" v-model="f.serverId" class="input"><option v-for="s in banServers" :key="s.id" :value="s.id">{{ s.name }}</option></select></div>
        </ReachPicker>
        <fieldset class="m-0 border-0 p-0"><legend class="label">{{ t('players.duration') }}</legend>
          <div class="flex flex-wrap gap-2"><button v-for="d in DUR" :key="d.k" type="button" class="chip" :aria-pressed="f.duration === d.v" @click="f.duration = d.v">{{ t(`duration.${d.k}`) }}</button></div></fieldset>
        <AnnounceField v-if="auth.canAny('chat.send')" v-model="f.announce" kind="ban" :name="f.name" :reason="f.reason" :minutes="f.duration" />
      </form>
      <template #footer>
        <button type="button" class="btn" @click="adding = false">{{ t('common.cancel') }}</button>
        <button type="submit" form="add-ban" class="btn btn-danger" :disabled="busy || !typedOk">{{ t('bans.addSubmit') }}</button>
      </template>
    </Dialog>
    </template>
  </section>
</template>
