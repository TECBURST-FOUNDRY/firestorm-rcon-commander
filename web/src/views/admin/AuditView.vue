<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuditTable from '../../components/AuditTable.vue'
import FilterSheet from '../../components/FilterSheet.vue'
import PageHeader from '../../components/PageHeader.vue'
import SearchField from '../../components/SearchField.vue'
import { useCrossing } from '../../lib/crossing'
import { fillScreen, useBareMain } from '../../lib/page'
import { one } from '../../lib/urlState'
import { useWide } from '../../lib/useMedia'
import { api, type AuditEntry } from '../../api'
import { errorMessage } from '../../i18n'
import { fmtDateTime } from '../../lib/format'
import { offsetOf, pageAfterLoad } from '../../lib/paging'
import { AUDIT_ACTIONS, auditActionKey, localToInstant } from '../../lib/rbacUi'
import { usePaging } from '../../lib/usePaging'
import MaskedText from '../../components/MaskedText.vue'
import Pager from '../../components/Pager.vue'
import { useFleet } from '../../stores/fleet'

const { t, te } = useI18n()
/** The plain name of an action; a code this UI does not know is shown as it is. */
const actionName = (a: string) => (te(auditActionKey(a)) ? t(auditActionKey(a)) : a)
const wide = useWide()
const table = ref<InstanceType<typeof AuditTable>>()
useBareMain(wide)
const route = useRoute()
const router = useRouter()
const fleet = useFleet()
const { page, size, setPage, setSize } = usePaging()
const f = reactive({
  actor: String(route.query.actor ?? ''),
  server: String(route.query.server ?? ''),
  action: String(route.query.action ?? ''),
  from: String(route.query.from ?? ''),
  to: String(route.query.to ?? ''),
})
const rows = ref<AuditEntry[] | null>(null)
const total = ref(0)
const error = ref('')
const busy = ref(false)
let seq = 0

const serverName = (id: string) => (id ? (fleet.byId(id)?.name ?? id) : '')
async function load() {
  if (wide.value) return // the table of the desktop loads for itself (AuditTable.vue)
  const my = ++seq
  busy.value = true
  error.value = ''
  try {
    const r = await api.audit({
      actor: f.actor.trim() || undefined,
      server: f.server || undefined,
      action: f.action || undefined,
      from: localToInstant(f.from),
      to: localToInstant(f.to),
      limit: size.value,
      offset: offsetOf(page.value, size.value),
    })
    if (my !== seq) return
    const fix = pageAfterLoad(page.value, r.total, size.value, r.items.length)
    if (fix !== null) {
      await setPage(fix, true)
      return
    }
    rows.value = r.items
    total.value = r.total
  } catch (e) {
    if (my === seq) {
      error.value = errorMessage(e)
      rows.value = rows.value ?? []
    }
  } finally {
    if (my === seq) busy.value = false
  }
}
function apply() {
  void router.replace({ query: { ...Object.fromEntries(Object.entries(f).filter(([, v]) => v)) } })
}
function reset() {
  Object.assign(f, { actor: '', server: '', action: '', from: '', to: '' })
  apply()
}
onMounted(() => {
  fleet.start()
  void load()
})
watch(() => [route.query, size.value], load)
const { start, quiet } = useCrossing(wide, {
  give: () => {
    clearTimeout(typing)
    return f.actor
  },
  take: () => {
    for (const k of Object.keys(f) as (keyof typeof f)[]) f[k] = one(route.query[k])
    f.actor = table.value?.text() ?? f.actor
    void load()
  },
})
// typing applies by itself
let typing: ReturnType<typeof setTimeout> | undefined
watch(
  () => f.actor,
  () => {
    if (!quiet()) {
      clearTimeout(typing)
      typing = setTimeout(apply, 300)
    }
  },
)
const hasFilter = () => Object.values(f).some(Boolean)
</script>

<template>
  <section :class="fillScreen ? 'flex min-h-0 flex-auto flex-col' : ''">
    <PageHeader dense :title="t('audit.title')" :intro="t('audit.intro')" />
    <AuditTable v-if="wide" ref="table" :start="start" :action-name="actionName" />
    <template v-else>
      <!-- Phone: who is a search field, the rest a sheet; both apply at once -->
      <div class="mb-2 flex items-center gap-2">
        <SearchField id="af-actor" v-model="f.actor" :label="t('audit.actor')" />
        <FilterSheet :count="[f.server, f.action, f.from, f.to].filter(Boolean).length" @clear="reset">
          <div>
            <label class="label" for="af-server">{{ t('audit.server') }}</label>
            <select id="af-server" v-model="f.server" class="input" @change="apply">
              <option value="">{{ t('audit.anyServer') }}</option>
              <option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ bidiSafe(s.name) }}</option>
            </select>
          </div>
          <div>
            <label class="label" for="af-action">{{ t('audit.action') }}</label>
            <select id="af-action" v-model="f.action" class="input" @change="apply">
              <option value="">{{ t('audit.anyAction') }}</option>
              <option v-for="a in AUDIT_ACTIONS" :key="a" :value="a">{{ actionName(a) }}</option>
            </select>
          </div>
          <div>
            <label class="label" for="af-from">{{ t('audit.from') }}</label><input
              id="af-from"
              v-model="f.from"
              class="input"
              type="datetime-local"
              @change="apply"
            />
          </div>
          <div>
            <label class="label" for="af-to">{{ t('audit.to') }}</label><input
              id="af-to"
              v-model="f.to"
              class="input"
              type="datetime-local"
              @change="apply"
            />
          </div>
        </FilterSheet>
      </div>

      <div v-if="error" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
        <span class="flex-1">{{ error }}</span><button type="button" class="btn" @click="load">
          {{ t('common.retry') }}
        </button>
      </div>
      <div v-else-if="!rows" class="flex flex-col gap-2" aria-busy="true">
        <div v-for="i in 5" :key="i" class="skeleton h-14" />
      </div>
      <p v-else-if="!rows.length" class="card m-0 p-4 text-muted" role="status">
        {{ hasFilter() ? t('audit.emptyFiltered') : t('audit.empty') }}
      </p>
      <ul v-else class="list" data-testid="audit-list" :aria-busy="busy">
        <li v-for="e in rows" :key="e.id" class="px-3.5 py-2">
          <div class="flex items-baseline gap-2">
            <span class="min-w-0 flex-1 break-words"
              ><span class="font-semibold" dir="auto">{{ bidiSafe(e.actor || t('audit.system')) }}</span
              ><span class="text-muted"> · </span><span :title="e.action">{{ actionName(e.action) }}</span></span
            ><time class="row-sub num flex-none" :datetime="e.ts">{{ fmtDateTime(e.ts) }}</time>
          </div>
          <p v-if="e.serverId || e.target || e.detail" class="row-sub m-0 break-words">
            <bdi>{{ bidiSafe(serverName(e.serverId)) }}</bdi><template v-if="e.serverId && (e.target || e.detail)">
              · </template
            ><MaskedText :text="e.target" /><template v-if="e.detail"
              >{{ e.target ? ' · ' : '' }}<MaskedText :text="e.detail"
            /></template>
          </p>
        </li>
      </ul>
      <Pager
        v-if="rows && total > 0"
        class="mt-4"
        :page="page"
        :size="size"
        :total="total"
        :shown="rows.length"
        :busy="busy"
        id-prefix="audit"
        @update:page="setPage($event)"
        @update:size="setSize($event)"
      />
    </template>
  </section>
</template>
