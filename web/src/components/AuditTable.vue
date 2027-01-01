<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The audit log on the desktop. The server sends it newest first and cuts the pages, so no head sorts it. There is nothing to
// do with an entry but to read it: a row opens beside the table and has no menu.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { X } from 'lucide-vue-next'
import { api, type AuditEntry } from '../api'
import ListTable from './ListTable.vue'
import MaskedText from './MaskedText.vue'
import { actorInAddress, actorsOf } from '../lib/adminLists'
import type { Column } from '../lib/dataTable'
import { fmtDateTime, zoneHint } from '../lib/format'
import { isoList } from '../i18n'
import { AUDIT_ACTIONS, localToInstant } from '../lib/rbacUi'
import { NEW_LIST, usePagedList, useSearchText, type Entry } from '../lib/tableState'
import { KEY_FORMS, one, useQueryWriter } from '../lib/urlState'
import { useFleet } from '../stores/fleet'

const props = defineProps<{
  actionName: (a: string) => string
  /** the actor the phone's layout searched for until now (lib/crossing.ts) */ start?: string
}>()
const { t } = useI18n()
const list = ref<{ refocus: () => void }>()
const route = useRoute()
const fleet = useFleet()
const write = useQueryWriter()

const actors = ref<ReadonlySet<string>>(new Set())
const {
  q: actor,
  needle,
  onInput,
  publish,
  clear,
} = useSearchText(write, {
  start: props.start,
  key: 'actor',
  wait: 300,
  safe: (text) => actorInAddress(text, actors.value),
})
const FILTERS = ['server', 'action', 'from', 'to'] as const
const f = computed(
  () => Object.fromEntries(FILTERS.map((k) => [k, one(route.query[k])])) as Record<(typeof FILTERS)[number], string>,
)
const set = (k: (typeof FILTERS)[number], e: Event) =>
  write(
    { ...NEW_LIST, [k]: (e.target as HTMLInputElement).value || undefined },
    { push: k === 'server' || k === 'action' },
  )
const filtered = computed(() => !!actor.value || Object.values(f.value).some(Boolean))
function reset() {
  clear()
  write(Object.fromEntries(FILTERS.map((k) => [k, undefined])), { push: true })
  list.value?.refocus()
}
const { rows, error, busy, stale, load, paging, setPage, setSize } = usePagedList({
  write,
  args: () => ({
    actor: needle.value || undefined,
    server: f.value.server || undefined,
    action: f.value.action || undefined,
    from: localToInstant(f.value.from),
    to: localToInstant(f.value.to),
  }),
  fetch: (a, p) => api.audit({ ...a, ...p }),
  onLoad: (r) => {
    actors.value = actorsOf(r.items)
    publish()
  },
})
defineExpose({ text: () => actor.value })
const entries = computed<Entry<AuditEntry>[] | null>(
  () => rows.value && rows.value.map((of) => ({ id: String(of.id), joinedAt: of.ts, of })),
)
const serverName = (id: string) => (id ? (fleet.byId(id)?.name ?? id) : '')
const who = (e: AuditEntry) => e.actor || t('audit.system')
type Col = 'time' | 'actor' | 'action' | 'server' | 'target' | 'detail'
const columns = computed<Column<Col>[]>(() => [
  { key: 'time', label: t('audit.time') },
  { key: 'actor', label: t('audit.actor'), head: true },
  { key: 'action', label: t('audit.action') },
  { key: 'server', label: t('audit.server'), from: 860 },
  { key: 'target', label: t('audit.target') },
  { key: 'detail', label: t('players.details'), from: 1000 },
])
</script>

<template>
  <ListTable
    id="audit"
    ref="list"
    v-model:q="actor"
    :label="t('audit.title')"
    :search-label="t('audit.actor')"
    :entries="entries"
    :name-of="(e: AuditEntry) => isoList([who(e), actionName(e.action)])"
    :columns="columns"
    :empty="filtered ? t('audit.emptyFiltered') : t('audit.empty')"
    :error="error"
    :busy="busy"
    :stale="stale"
    :paging="paging"
    scope="@audit"
    :form="KEY_FORMS.number"
    :write="write"
    @search="onInput"
    @retry="load"
    @page="setPage"
    @size="setSize"
  >
    <template #filters>
      <label class="sr-only" for="af-server">{{ t('audit.server') }}</label>
      <select id="af-server" class="fld w-[140px]" :value="f.server" @change="set('server', $event)">
        <option value="">{{ t('audit.anyServer') }}</option>
        <option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ bidiSafe(s.name) }}</option>
      </select>
      <label class="sr-only" for="af-action">{{ t('audit.action') }}</label>
      <select id="af-action" class="fld w-[140px]" :value="f.action" @change="set('action', $event)">
        <option value="">{{ t('audit.anyAction') }}</option>
        <option v-for="a in AUDIT_ACTIONS" :key="a" :value="a">{{ actionName(a) }}</option>
      </select>
      <span class="flex items-center gap-[6px]"
        ><label class="text-muted" for="af-from">{{ t('audit.from') }}</label
        ><input
          id="af-from"
          class="fld w-[184px]"
          type="datetime-local"
          :value="f.from"
          @change="set('from', $event)" />
        <label class="ms-[2px] text-muted" for="af-to">{{ t('audit.to') }}</label><input
          id="af-to"
          class="fld w-[184px]"
          type="datetime-local"
          :value="f.to"
          @change="set('to', $event)"
      /></span>
      <button v-if="filtered" type="button" class="ctl ctl-ghost" data-testid="audit-reset" @click="reset">
        <X :size="16" aria-hidden="true" />{{ t('audit.reset') }}
      </button>
    </template>
    <template #cell="{ row: e, col }">
      <time v-if="col === 'time'" class="num" :datetime="e.ts">{{ fmtDateTime(e.ts) }}</time>
      <span v-else-if="col === 'actor'" class="block max-w-[180px] truncate font-semibold" dir="auto">{{
        bidiSafe(who(e))
      }}</span>
      <span v-else-if="col === 'action'" class="block max-w-[clamp(150px,16vw,320px)] truncate">{{
        props.actionName(e.action)
      }}</span>
      <span v-else-if="col === 'server'" class="block max-w-[220px] truncate" dir="auto">{{
        bidiSafe(serverName(e.serverId) || '–')
      }}</span>
      <span
        v-else
        class="mono block truncate"
        :class="col === 'target' ? 'max-w-[clamp(120px,15vw,460px)]' : 'max-w-[clamp(140px,24vw,640px)]'"
        ><MaskedText :text="e[col] || '–'"
      /></span>
    </template>
    <template #pane="{ row: e }">
      <dl
        class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[6px] [&>dd]:m-0 [&>dd]:[overflow-wrap:anywhere]"
        data-testid="audit-pane"
      >
        <dt class="text-muted">{{ t('audit.time') }}</dt>
        <dd>
          {{ fmtDateTime(e.ts) }}<span v-if="zoneHint()" class="text-muted"> {{ zoneHint() }}</span>
        </dd>
        <dt class="text-muted">{{ t('audit.actor') }}</dt>
        <dd dir="auto">{{ bidiSafe(who(e)) }}</dd>
        <dt class="text-muted">{{ t('audit.action') }}</dt>
        <dd>
          {{ props.actionName(e.action) }} <span class="mono text-muted">{{ e.action }}</span>
        </dd>
        <template v-if="e.serverId"
          ><dt class="text-muted">{{ t('audit.server') }}</dt>
          <dd>
            <RouterLink
              v-if="fleet.byId(e.serverId)"
              :to="`/servers/${e.serverId}`"
              class="inline-flex min-h-[24px] items-center text-accent-text"
              dir="auto"
              >{{ bidiSafe(serverName(e.serverId)) }}</RouterLink><template v-else>{{ e.serverId }}</template>
          </dd></template
        >
        <template v-if="e.target"
          ><dt class="text-muted">{{ t('audit.target') }}</dt>
          <dd class="mono"><MaskedText :text="e.target" /></dd
        ></template>
        <template v-if="e.detail"
          ><dt class="text-muted">{{ t('players.details') }}</dt>
          <dd class="mono"><MaskedText :text="e.detail" /></dd
        ></template>
      </dl>
    </template>
    <template #note
      ><p class="m-0 text-muted" role="note">{{ t('table.newest') }}</p></template
    >
  </ListTable>
</template>
