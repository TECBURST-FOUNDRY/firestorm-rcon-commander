<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The visits to a server on the desktop. The server sends them newest first and cuts the pages, so no head sorts them. No
// selection either: one person has many visits, and several bans of the same person help nobody.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Ban as BanIcon } from 'lucide-vue-next'
import { api, type Session } from '../api'
import HistoryBanDialog from './HistoryBanDialog.vue'
import IdList from './IdList.vue'
import ListTable from './ListTable.vue'
import Sensitive from './Sensitive.vue'
import TeamBadge from './TeamBadge.vue'
import type { Column, MenuItem } from '../lib/dataTable'
import { fmtDateTime, fmtDuration, zoneHint } from '../lib/format'
import { banTargetOf } from '../lib/historyBan'
import { keyed } from '../lib/keys'
import { searchesSensitive } from '../lib/searchTerm'
import { useServerPerms } from '../lib/perms'
import { useServer } from '../lib/serverContext'
import { usePagedList, useSearchText, type Entry } from '../lib/tableState'
import { KEY_FORMS, useQueryWriter } from '../lib/urlState'
import { usePrefs } from '../stores/prefs'

const props = defineProps<{ /** what the phone's layout searched for until now (lib/crossing.ts) */ start?: string }>()
const { t } = useI18n()
const ctx = useServer()
const perms = useServerPerms()
const prefs = usePrefs()
const write = useQueryWriter()
const server = ctx.id.value // another server is another table (HistoryTab.vue)
const list = ref<{ refocus: () => void }>()
const dlg = ref<InstanceType<typeof HistoryBanDialog>>()

const { q, needle, onInput } = useSearchText(write, { start: props.start }) // linked from the chat: ?q=<name>
// With privacy on, a query that looks like an IP/HWID/UUID is not sent: matches would leak what the mask hides.
const blocked = computed(() => prefs.privacy && searchesSensitive(needle.value))
const { rows, error, busy, stale, load, paging, setPage, setSize } = usePagedList({
  write,
  args: () => (blocked.value ? null : { q: needle.value }),
  fetch: (a, p) => api.history(server, a.q, p),
})
defineExpose({ text: () => q.value })
const entries = computed<Entry<Session>[] | null>(
  () => rows.value && rows.value.map((of) => ({ id: String(of.id), joinedAt: of.joinedAt, of })),
)
type Col = 'name' | 'team' | 'joined' | 'played' | 'ip' | 'hwid'
const columns = computed<Column<Col>[]>(() => [
  { key: 'name', label: t('players.name'), head: true },
  { key: 'team', label: t('players.teamCol'), from: 640 },
  { key: 'joined', label: t('players.joined') },
  { key: 'played', label: t('history.colPlayed'), end: true },
  { key: 'ip', label: 'IP', from: rows.value?.some((s) => s.ip.includes(':')) ? 960 : 800 /* an IPv6 is wider */ },
  { key: 'hwid', label: 'HWID', from: 1160 },
])
const ban = (s: Session) => dlg.value?.show(banTargetOf(s))
const canBan = computed(() => perms.can('players.ban'))
const menu = (s: Session): MenuItem[] =>
  canBan.value ? [{ key: 'ban', label: t('players.ban'), icon: BanIcon, danger: true, run: () => ban(s) }] : []
</script>

<template>
  <ListTable
    id="hist"
    ref="list"
    v-model:q="q"
    :label="t('tabs.history')"
    :search-label="t('history.search')"
    :entries="entries"
    :name-of="(s: Session) => s.name"
    :columns="columns"
    :menu="menu"
    :empty="t('history.empty')"
    :error="error"
    :busy="busy"
    :stale="stale"
    :paging="paging"
    :scope="`@history.${server}`"
    :form="KEY_FORMS.number"
    :write="write"
    @search="onInput"
    @retry="load"
    @page="setPage"
    @size="setSize"
  >
    <template #filters
      ><p v-if="blocked" class="m-0 text-muted" role="status">{{ t('privacy.searchBlocked') }}</p></template
    >
    <template #cell="{ row: s, col }">
      <span v-if="col === 'name'" class="flex items-center gap-[8px]"
        ><span class="max-w-[260px] truncate font-semibold" dir="auto">{{ bidiSafe(s.name) }}</span
        ><span v-if="!s.leftAt" class="badge badge-ok flex-none">{{ t('history.online') }}</span></span
      >
      <TeamBadge v-else-if="col === 'team'" :team="s.team" />
      <template v-else-if="col === 'joined'">{{ fmtDateTime(s.joinedAt) }}</template>
      <template v-else-if="col === 'played'">{{ fmtDuration(s.joinedAt, s.leftAt) }}</template>
      <span v-else class="[&_.mono]:!break-normal [&_.mono]:whitespace-nowrap"
        ><Sensitive :value="s[col]" :kind="col" :keyed="keyed(s, col)"
      /></span>
    </template>
    <template v-if="canBan" #action="{ row: s, width }"
      ><button v-if="width >= 720" type="button" tabindex="-1" class="ctl" data-testid="row-ban" @click="ban(s)">
        {{ t('players.ban') }}
      </button></template
    >
    <template #pane="{ row: s }">
      <p class="m-0 flex flex-wrap items-center gap-[6px]">
        <TeamBadge :team="s.team" /><span v-if="!s.leftAt" class="badge badge-ok">{{ t('history.online') }}</span>
      </p>
      <dl class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[4px]">
        <dt class="text-muted">{{ t('players.joined') }}</dt>
        <dd class="m-0">
          {{ fmtDateTime(s.joinedAt) }}<span v-if="zoneHint()" class="text-muted"> {{ zoneHint() }}</span>
        </dd>
        <dt class="text-muted">{{ t('history.colPlayed') }}</dt>
        <dd class="m-0">{{ fmtDuration(s.joinedAt, s.leftAt) }}</dd>
      </dl>
      <section>
        <h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('players.identity') }}</h3>
        <IdList
          :o="s"
          class="[&>dd:first-of-type]:overflow-x-auto [&>dd:first-of-type_.mono]:!break-normal [&>dd:first-of-type_.mono]:whitespace-nowrap [&>dd:first-of-type_button]:!-outline-offset-2"
        />
      </section>
      <div v-if="canBan">
        <button type="button" class="ctl ctl-risk" data-testid="pane-ban" @click="ban(s)">
          <BanIcon :size="16" aria-hidden="true" />{{ t('players.ban') }}
        </button>
      </div>
    </template>
    <template #note
      ><p class="m-0 text-muted" role="note">{{ t('table.newest') }}</p>
      <p v-if="!perms.sees.value" class="m-0 flex-[1_1_300px] text-muted" role="note" data-testid="no-identifiers">
        {{ t('privacy.noPermission') }}
      </p></template
    >
  </ListTable>
  <HistoryBanDialog ref="dlg" @banned="load" @closed="list?.refocus()" />
</template>
