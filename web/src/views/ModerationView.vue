<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The messages the scoring service wants a person to look at (docs/chat-moderation.md). Three views: to decide (flagged),
// more messages (nobody has to work through them) and decided. A decision punishes nobody; punishing is a separate step
// that starts from the link to the player. Before a decision nothing here hints at a score or a reason.
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Loader2, RefreshCw, TriangleAlert } from 'lucide-vue-next'
import PageHeader from '../components/PageHeader.vue'
import FilterSheet from '../components/FilterSheet.vue'
import ChatReviewCard from '../components/ChatReviewCard.vue'
import VerdictHelp from '../components/VerdictHelp.vue'
import { api, ApiError, type ChatReviewItem, type ChatReviewView, type ChatServiceState, type ChatVerdict } from '../api'
import { errorMessage } from '../i18n'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { useChatReview } from '../stores/chatReview'
import { useToasts } from '../stores/toast'
import { useWide } from '../lib/useMedia'
import { fmtNumber } from '../lib/format'
import { mergePage, loadMoreOffset, nextOpenId, replaceItem } from '../lib/chatReview'
import { playerLink, resolveChatPlayer } from '../lib/chatPlayers'

const PAGE = 25
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuth()
const fleet = useFleet()
const review = useChatReview()
const toasts = useToasts()
const wide = useWide()

const VIEWS: ChatReviewView[] = ['open', 'other', 'done']
const view = computed<ChatReviewView>(() => (VIEWS as string[]).includes(String(route.query.view)) ? route.query.view as ChatReviewView : 'open')
const server = computed(() => (typeof route.query.server === 'string' ? route.query.server : ''))
// the servers this account may review, for the filter (only when there is more than one)
const servers = computed(() => fleet.all.filter((s) => auth.can(s.id, 'chat.review')).sort((a, b) => a.name.localeCompare(b.name)))
const nameOf = (id: string) => fleet.all.find((s) => s.id === id)?.name ?? id
function setQuery(patch: Record<string, string>) {
  const q = { ...route.query, ...patch }
  for (const k of Object.keys(q)) if (q[k] === '' || (k === 'view' && q[k] === 'open')) delete q[k]
  void router.replace({ query: q })
}

const items = ref<ChatReviewItem[] | null>(null)
const total = ref(0)
const openNow = computed(() => review.open ?? 0)
const error = ref('')
const loading = ref(false)
const more = ref(false)
let run = 0
async function load(append = false) {
  const mine = ++run
  const counted = review.generation
  error.value = ''
  if (append) more.value = true; else loading.value = true
  try {
    const r = await api.chatReviews({ view: view.value, server: server.value || undefined, limit: PAGE, offset: append ? loadMoreOffset(items.value ?? [], view.value) : 0 })
    if (mine !== run) return
    items.value = append ? mergePage(items.value ?? [], r.items) : r.items
    total.value = r.total
    review.set(r.open, counted)
  } catch (e) {
    if (mine !== run) return
    error.value = errorMessage(e)
    if (!append) items.value = items.value ?? []
  } finally { if (mine === run) { loading.value = false; more.value = false } }
}
onMounted(() => { void load(); void loadService() })
onUnmounted(() => { run++ })
watch([view, server], () => { items.value = null; void load() })
// how many the server still has for this view that are not on the screen (decided ones on the screen are not in its total)
const left = computed(() => Math.max(0, total.value - loadMoreOffset(items.value ?? [], view.value)))

// ---- deciding ----
const sending = ref<Record<string, ChatVerdict | null>>({})
const errors = ref<Record<string, string>>({})
const cards = ref<Record<string, InstanceType<typeof ChatReviewCard> | null>>({})
async function decide(it: ChatReviewItem, v: ChatVerdict) {
  sending.value = { ...sending.value, [it.id]: v }
  errors.value = { ...errors.value, [it.id]: '' }
  try {
    const next = await api.chatVerdict(it.serverId, it.id, v)
    // in place: the list does not jump under the finger; it is read again when the view is opened the next time
    items.value = replaceItem(items.value ?? [], next)
    review.decided(view.value === 'open' && it.verdict === null)
    void nextTick(() => cards.value[it.id]?.focusChange())
  } catch (e) {
    errors.value = { ...errors.value, [it.id]: e instanceof ApiError && e.code === 'check_not_found' ? t('moderation.checkGone') : errorMessage(e) }
  } finally { sending.value = { ...sending.value, [it.id]: null } }
}
function next(it: ChatReviewItem) {
  const id = nextOpenId(items.value ?? [], it.id)
  const c = id ? cards.value[id] : null
  if (c) { c.focusFirst(); (document.getElementById(`rv-${id}`) ?? document.body).scrollIntoView?.({ block: 'center' }) } else toasts.info(t('moderation.noNext'))
}
const hasNext = (it: ChatReviewItem) => !!nextOpenId(items.value ?? [], it.id)

// the player behind the marked message: online -> Players tab; else the history with the name
const opening = ref('')
async function showPlayer(it: ChatReviewItem) {
  const name = it.messages.find((m) => m.target)?.name ?? ''
  if (!name) return
  opening.value = it.id
  try {
    const d = await api.server(it.serverId)
    const p = resolveChatPlayer(d.playerList, { playerId: '', name })
    if (p) { await router.push(playerLink(it.serverId, p.id)); return }
  } catch { /* the history is the fallback */ } finally { opening.value = '' }
  if (auth.can('history.view', it.serverId)) await router.push({ path: `/servers/${encodeURIComponent(it.serverId)}/history`, query: { q: name } })
  else toasts.info(t('moderation.playerNotFound'))
}

// ---- the state of the service, for those who can open its settings ----
const service = ref<ChatServiceState | null>(null)
const canSettings = computed(() => auth.canGlobal('settings.manage'))
async function loadService() {
  if (!canSettings.value) return
  try { service.value = (await api.chatSettings()).state } catch { service.value = null }
}
const stopped = computed(() => !!service.value && service.value !== 'ok' && service.value !== 'connecting')

const empty = computed(() => ({ open: t('moderation.emptyOpen'), other: t('moderation.emptyOther'), done: t('moderation.emptyDone') })[view.value])
const filterCount = computed(() => (server.value ? 1 : 0))
const viewLabel = (v: ChatReviewView) => ({ open: t('moderation.viewOpen'), other: t('moderation.viewOther'), done: t('moderation.viewDone') })[v]
</script>

<template>
  <section class="mx-auto flex max-w-3xl flex-col gap-3" data-testid="moderation">
    <PageHeader flush :title="t('nav.moderation')" :intro="t('moderation.intro')" :action="t('moderation.reload')" :icon="RefreshCw" :busy="loading" testid="moderation-reload" @action="load()" />

    <div v-if="stopped" class="card flex flex-wrap items-center gap-x-3 gap-y-1 border-warn p-3" role="status" data-testid="moderation-stopped">
      <TriangleAlert :size="20" class="flex-none text-warn" aria-hidden="true" />
      <span class="min-w-0 flex-1">{{ t(`chatmod.stateText_${service}`) }}</span>
      <RouterLink to="/chat-moderation" class="font-semibold">{{ t('moderation.openSettings') }}</RouterLink>
    </div>

    <div class="flex items-center gap-2">
      <div class="seg seg-wrap flex-1 lg:max-w-md lg:flex-none" role="group" :aria-label="t('moderation.views')">
        <button v-for="v in VIEWS" :key="v" type="button" :aria-pressed="view === v" :data-testid="`view-${v}`" @click="setQuery({ view: v })">
          {{ viewLabel(v) }}<span v-if="v === 'open' && openNow" class="num ml-1" aria-hidden="true">{{ openNow }}</span><span v-if="v === 'open' && openNow" class="sr-only"> ({{ t('moderation.openCount', openNow) }})</span>
        </button>
      </div>
      <template v-if="servers.length > 1">
        <FilterSheet v-if="!wide" :count="filterCount" @clear="setQuery({ server: '' })">
          <div><label class="fld-label" for="mod-server">{{ t('moderation.server') }}</label>
            <select id="mod-server" class="input" :value="server" @change="setQuery({ server: ($event.target as HTMLSelectElement).value })"><option value="">{{ t('moderation.allServers') }}</option><option v-for="s in servers" :key="s.id" :value="s.id">{{ s.name }}</option></select></div>
        </FilterSheet>
        <div v-else class="ml-auto min-w-0 max-w-xs flex-1">
          <label class="sr-only" for="mod-server-d">{{ t('moderation.server') }}</label>
          <select id="mod-server-d" class="input" :value="server" data-testid="moderation-server" @change="setQuery({ server: ($event.target as HTMLSelectElement).value })"><option value="">{{ t('moderation.allServers') }}</option><option v-for="s in servers" :key="s.id" :value="s.id">{{ s.name }}</option></select>
        </div>
      </template>
    </div>
    <VerdictHelp v-if="view !== 'done'" />
    <p v-if="view === 'other'" class="m-0 text-[14px] text-muted" data-testid="other-hint">{{ t('moderation.otherHint') }}</p>
    <p v-else-if="view === 'done'" class="m-0 text-[14px] text-muted">{{ t('moderation.doneHint') }}</p>

    <div v-if="error" class="card flex flex-wrap items-center gap-3 p-4" role="alert" data-testid="moderation-error"><span class="min-w-0 flex-1">{{ error }}</span><button type="button" class="btn" @click="load()">{{ t('common.retry') }}</button></div>
    <div v-if="!items" class="grid gap-3" aria-busy="true" role="status"><span class="sr-only">{{ t('common.loading') }}</span><div v-for="i in 3" :key="i" class="skeleton h-44" /></div>
    <p v-else-if="!items.length && !error" class="card m-0 p-8 text-center" :class="view === 'open' ? '' : 'text-muted'" role="status" data-testid="moderation-empty">{{ empty }}</p>
    <ul v-else class="m-0 grid list-none gap-3 p-0" :aria-label="viewLabel(view)" :aria-busy="loading">
      <li v-for="it in items" :key="it.id">
        <ChatReviewCard :ref="(c) => { cards[it.id] = c as InstanceType<typeof ChatReviewCard> | null }" :item="it" :server-name="nameOf(it.serverId)" :sending="sending[it.id]" :error="errors[it.id]" :has-next="hasNext(it)" @decide="decide(it, $event)" @next="next(it)" @player="showPlayer(it)" />
      </li>
    </ul>
    <div v-if="items && items.length && left > 0" class="flex justify-center">
      <button type="button" class="btn" :disabled="more" data-testid="moderation-more" @click="load(true)"><Loader2 v-if="more" :size="18" class="animate-spin" aria-hidden="true" />{{ t('moderation.more', { n: fmtNumber(left) }) }}</button>
    </div>
  </section>
</template>
