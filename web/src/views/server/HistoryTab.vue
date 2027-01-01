<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Ban as BanIcon, ChevronRight } from 'lucide-vue-next'
import { api, type Session } from '../../api'
import { errorMessage, iso, isoList } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import { searchesSensitive } from '../../lib/searchTerm'
import { fmtDateTime, fmtDuration, zoneHint } from '../../lib/format'
import { usePrefs } from '../../stores/prefs'
import { useServerPerms } from '../../lib/perms'
import HistoryTable from '../../components/HistoryTable.vue'
import HistoryBanDialog from '../../components/HistoryBanDialog.vue'
import Dialog from '../../components/Dialog.vue'
import IdList from '../../components/IdList.vue'
import SearchField from '../../components/SearchField.vue'
import { useCrossing } from '../../lib/crossing'
import { banTargetOf } from '../../lib/historyBan'
import { one } from '../../lib/urlState'
import { useWide } from '../../lib/useMedia'
import { usePicked } from '../../lib/usePicked'
import Pager from '../../components/Pager.vue'
import { usePaging } from '../../lib/usePaging'
import { offsetOf, pageAfterLoad } from '../../lib/paging'

const { t } = useI18n()
const wide = useWide()
const table = ref<InstanceType<typeof HistoryTable>>()
const { item: picked, open: pickedOpen, then } = usePicked<Session>()
const ctx = useServer()
const perms = useServerPerms()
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
const blocked = () => prefs.privacy && searchesSensitive(q.value)
let run = 0
async function load() {
  if (wide.value || blocked()) return // the table of the desktop loads for itself (HistoryTable.vue)
  const mine = ++run
  error.value = ''
  busy.value = true
  try {
    const r = await api.history(ctx.id.value, q.value.trim(), {
      limit: size.value,
      offset: offsetOf(page.value, size.value),
    })
    if (mine !== run) return
    rows.value = r.items
    total.value = r.total
    const back = pageAfterLoad(page.value, r.total, size.value, r.items.length)
    if (back) void setPage(back, true) // the list shrank: the page watcher reloads
  } catch (e) {
    if (mine === run) {
      error.value = errorMessage(e)
      rows.value = rows.value ?? []
    }
  } finally {
    if (mine === run) busy.value = false
  }
}
// a new search starts on page 1; a page or size change reloads at once
watch([q, () => prefs.privacy], () => {
  if (quiet()) return
  clearTimeout(timer)
  if (page.value > 1) void setPage(1, true)
  timer = setTimeout(() => void load(), 250)
})
watch([page, size], () => {
  clearTimeout(timer)
  void load()
})
const { start, quiet } = useCrossing(wide, {
  give: () => q.value,
  take: () => {
    q.value = table.value?.text() ?? one(route.query.q)
    void load()
  },
})
onMounted(load)
const dlg = ref<InstanceType<typeof HistoryBanDialog>>()
const ban = (s: Session) => dlg.value?.show(banTargetOf(s))
</script>

<template>
  <HistoryTable v-if="wide" ref="table" :key="ctx.id.value" :start="start" />
  <div v-else>
    <p class="hint !mt-0 mb-2">{{ t('history.intro') }}</p>
    <div class="mb-2 flex"><SearchField id="hist-q" v-model="q" :label="t('history.search')" /></div>
    <p v-if="blocked()" class="mb-3 mt-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p>
    <p v-if="error" class="field-error" role="alert">
      {{ error }} <button type="button" class="btn btn-sm ms-2" @click="load">{{ t('common.retry') }}</button>
    </p>
    <div v-if="!rows" class="grid gap-2" aria-busy="true"><div v-for="i in 6" :key="i" class="skeleton h-16" /></div>
    <div v-else-if="!rows.length" class="card p-8 text-center text-muted">{{ t('history.empty') }}</div>
    <template v-else>
      <ul class="list">
        <li
          v-for="(s, i) in rows"
          :key="s.playerId + s.joinedAt + i"
          class="[content-visibility:auto] [contain-intrinsic-size:auto_54px]"
        >
          <button
            type="button"
            class="row row-2"
            :class="s.team === 'GDI' ? 'row-gdi' : s.team === 'Nod' ? 'row-nod' : 'row-spec'"
            aria-haspopup="dialog"
            data-testid="history-row"
            @click="picked = s"
          >
            <span class="min-w-0 flex-1"
              ><span class="row-title block truncate" dir="auto">{{ bidiSafe(s.name) }}</span
              ><span class="row-sub num block truncate"
                >{{ fmtDateTime(s.joinedAt) }} ·
                {{ t('history.played', { d: fmtDuration(s.joinedAt, s.leftAt) }) }}</span
              ></span
            >
            <span v-if="!s.leftAt" class="dot dot-online" role="img" :aria-label="t('history.online')" /><ChevronRight
              :size="18"
              class="flex-none text-muted"
              aria-hidden="true"
            />
          </button>
        </li>
      </ul>
      <Pager
        class="mt-3"
        id-prefix="hist-b"
        :page="page"
        :size="size"
        :total="total"
        :shown="rows.length"
        :busy="busy"
        @update:page="setPage"
        @update:size="setSize"
      />
    </template>
    <Dialog
      v-model="pickedOpen"
      :title="iso(picked?.name ?? '')"
      :description="
        picked
          ? isoList(
              [
                picked.team,
                fmtDateTime(picked.joinedAt) + (zoneHint() ? ` ${zoneHint()}` : ''),
                fmtDuration(picked.joinedAt, picked.leftAt),
              ].filter(Boolean),
              ' · ',
            )
          : ''
      "
    >
      <div v-if="picked" class="grid gap-3">
        <IdList :o="picked" />
        <div v-if="perms.can('players.ban')" class="list">
          <button type="button" class="row row-danger" @click="then(ban)">
            <BanIcon :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
              t('players.ban')
            }}</span
            ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
          </button>
        </div>
      </div>
    </Dialog>
    <HistoryBanDialog ref="dlg" @banned="load" />
  </div>
</template>
