<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Ban as BanIcon, ChevronRight, Eraser, Search } from 'lucide-vue-next'
import { api, type Session } from '../../api'
import { errorMessage } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import { containsSensitive } from '../../lib/masker'
import { fmtDateTime, fmtDuration, zoneHint } from '../../lib/format'
import { usePrefs } from '../../stores/prefs'
import Sensitive from '../../components/Sensitive.vue'
import { keyed } from '../../lib/keys'
import { useServerPerms } from '../../lib/perms'
import TeamBadge from '../../components/TeamBadge.vue'
import HistoryBanDialog from '../../components/HistoryBanDialog.vue'
import ErasePlayerDialog from '../../components/ErasePlayerDialog.vue'
import { useAuth, PERM } from '../../stores/auth'
import Dialog from '../../components/Dialog.vue'
import IdList from '../../components/IdList.vue'
import SearchField from '../../components/SearchField.vue'
import { useWide } from '../../lib/useMedia'
import { usePicked } from '../../lib/usePicked'
import Pager from '../../components/Pager.vue'
import { usePaging } from '../../lib/usePaging'
import { offsetOf, pageAfterLoad } from '../../lib/paging'

const { t } = useI18n()
const wide = useWide()
const { item: picked, open: pickedOpen, then } = usePicked<Session>()
const ctx = useServer()
const perms = useServerPerms()
const auth = useAuth()
const canErase = computed(() => auth.canGlobal(PERM.erase))
const prefs = usePrefs()
const route = useRoute()
const { page, size, setPage, setSize } = usePaging()
const q = ref(typeof route.query.q === 'string' ? route.query.q : '') // linked from the chat: ?q=<name>
const rows = ref<Session[] | null>(null)
const total = ref(0)
const busy = ref(false)
const error = ref('')
let timer: ReturnType<typeof setTimeout> | undefined

// With privacy on, a query that looks like an IP/HWID/UUID is not sent: matches would leak what the mask hides.
const blocked = () => prefs.privacy && containsSensitive(q.value)
let run = 0
async function load() {
  if (blocked()) return
  const mine = ++run
  error.value = ''; busy.value = true
  try {
    const r = await api.history(ctx.id.value, q.value.trim(), { limit: size.value, offset: offsetOf(page.value, size.value) })
    if (mine !== run) return
    rows.value = r.items; total.value = r.total
    const back = pageAfterLoad(page.value, r.total, size.value, r.items.length)
    if (back) void setPage(back, true) // the list shrank: the page watcher reloads
  } catch (e) { if (mine === run) { error.value = errorMessage(e); rows.value = rows.value ?? [] } } finally { if (mine === run) busy.value = false }
}
// a new search starts on page 1; a page or size change reloads at once
watch([q, () => prefs.privacy], () => { clearTimeout(timer); if (page.value > 1) void setPage(1, true); timer = setTimeout(load, 250) })
watch([page, size], () => { clearTimeout(timer); void load() })
onMounted(load)
const eraser = ref<InstanceType<typeof ErasePlayerDialog>>()
const erase = (s: Session) => eraser.value?.show({ sessionId: s.id }, s.name)
const dlg = ref<InstanceType<typeof HistoryBanDialog>>()
const ban = (s: Session) => dlg.value?.show({ name: s.name, hwid: s.hwid, steamId: s.steamId, uuid: s.uuid, ip: s.ip, serverId: s.serverId, online: !s.leftAt, keys: s.keys, sessionId: s.id })
</script>

<template>
  <div>
    <p class="hint !mt-0 mb-2">{{ t('history.intro') }}</p>
    <div v-if="!wide" class="mb-2 flex"><SearchField id="hist-q" v-model="q" :label="t('history.search')" /></div>
    <div v-else class="relative mb-3">
      <Search :size="18" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden="true" />
      <label class="sr-only" for="hist-q">{{ t('history.search') }}</label>
      <input id="hist-q" v-model="q" type="search" class="input !pl-10" autocomplete="off" :placeholder="t('history.search')" />
    </div>
    <p v-if="blocked()" class="mb-3 mt-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p>
    <p v-if="error" class="field-error" role="alert">{{ error }} <button type="button" class="btn btn-sm ml-2" @click="load">{{ t('common.retry') }}</button></p>
    <div v-if="!rows" class="grid gap-2" aria-busy="true"><div v-for="i in 6" :key="i" class="skeleton h-16" /></div>
    <div v-else-if="!rows.length" class="card p-8 text-center text-muted">{{ t('history.empty') }}</div>
    <template v-else>
    <ul v-if="!wide" class="list">
      <li v-for="(s, i) in rows" :key="s.playerId + s.joinedAt + i" class="[content-visibility:auto] [contain-intrinsic-size:auto_54px]">
        <button type="button" class="row row-2" :class="s.team === 'GDI' ? 'row-gdi' : s.team === 'Nod' ? 'row-nod' : 'row-spec'" aria-haspopup="dialog" data-testid="history-row" @click="picked = s">
          <span class="min-w-0 flex-1"><span class="row-title block truncate">{{ s.name }}</span><span class="row-sub num block truncate">{{ fmtDateTime(s.joinedAt) }} · {{ t('history.played', { d: fmtDuration(s.joinedAt, s.leftAt) }) }}</span></span>
          <span v-if="!s.leftAt" class="dot dot-online" role="img" :aria-label="t('history.online')" /><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true" />
        </button>
      </li>
    </ul>
    <template v-else>
    <Pager class="mb-3" id-prefix="hist" :page="page" :size="size" :total="total" :shown="rows.length" :busy="busy" @update:page="setPage" @update:size="setSize" />
    <ul class="m-0 grid list-none grid-cols-1 gap-2 p-0 lg:grid-cols-2">
      <li v-for="(s, i) in rows" :key="s.playerId + s.joinedAt + i" class="card px-3.5 py-2.5 [content-visibility:auto] [contain-intrinsic-size:auto_96px]">
        <div class="flex flex-wrap items-center gap-x-3"><span class="text-base font-bold">{{ s.name }}</span><TeamBadge :team="s.team" />
          <span v-if="!s.leftAt" class="badge badge-ok">{{ t('history.online') }}</span></div>
        <div class="text-muted">{{ fmtDateTime(s.joinedAt) }}<span v-if="zoneHint()"> {{ zoneHint() }}</span> · {{ t('history.played', { d: fmtDuration(s.joinedAt, s.leftAt) }) }}</div>
        <dl class="m-0 mt-1 grid grid-cols-[3.2rem_1fr] gap-x-2">
          <dt class="text-muted">IP</dt><dd class="m-0"><Sensitive :value="s.ip" kind="ip" :keyed="keyed(s, 'ip')" copy /></dd>
          <dt class="text-muted">HWID</dt><dd class="m-0"><Sensitive :value="s.hwid" kind="hwid" :keyed="keyed(s, 'hwid')" copy /></dd>
        </dl>
        <button v-if="perms.can('players.ban')" type="button" class="btn btn-outline-danger btn-sm mt-2" @click="ban(s)"><BanIcon :size="16" aria-hidden="true" />{{ t('players.ban') }}<span class="sr-only"> {{ s.name }}</span></button>
        <button v-if="canErase" type="button" class="btn btn-sm mt-2 ml-2" data-testid="history-erase" @click="erase(s)"><Eraser :size="16" aria-hidden="true" />{{ t('erase.button') }}<span class="sr-only"> {{ s.name }}</span></button>
      </li>
    </ul>
    </template>
    <Pager class="mt-3" id-prefix="hist-b" :page="page" :size="size" :total="total" :shown="rows.length" :busy="busy" @update:page="setPage" @update:size="setSize" />
    </template>
    <Dialog v-model="pickedOpen" :title="picked?.name ?? ''" :description="picked ? [picked.team, fmtDateTime(picked.joinedAt) + (zoneHint() ? ` ${zoneHint()}` : ''), fmtDuration(picked.joinedAt, picked.leftAt)].filter(Boolean).join(' · ') : ''">
      <div v-if="picked" class="grid gap-3">
        <IdList :o="picked" />
        <div v-if="perms.can('players.ban')" class="list"><button type="button" class="row row-danger" @click="then(ban)"><BanIcon :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{ t('players.ban') }}</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></button></div>
        <div v-if="canErase" class="list"><button type="button" class="row" data-testid="history-erase-row" @click="then(erase)"><Eraser :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{ t('erase.button') }}</span><ChevronRight :size="18" class="ml-auto flex-none text-muted" aria-hidden="true" /></button></div>
      </div>
    </Dialog>
    <HistoryBanDialog ref="dlg" @banned="load" />
    <ErasePlayerDialog v-if="canErase" ref="eraser" @erased="load" />
  </div>
</template>
