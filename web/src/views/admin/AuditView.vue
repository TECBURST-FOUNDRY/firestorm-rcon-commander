<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import FilterSheet from '../../components/FilterSheet.vue'
import PageHeader from '../../components/PageHeader.vue'
import SearchField from '../../components/SearchField.vue'
import { useWide } from '../../lib/useMedia'
import { Search, X } from 'lucide-vue-next'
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
const route = useRoute()
const router = useRouter()
const fleet = useFleet()
const { page, size, setPage, setSize } = usePaging()
const f = reactive({ actor: String(route.query.actor ?? ''), server: String(route.query.server ?? ''), action: String(route.query.action ?? ''), from: String(route.query.from ?? ''), to: String(route.query.to ?? '') })
const rows = ref<AuditEntry[] | null>(null)
const total = ref(0)
const error = ref('')
const busy = ref(false)
let seq = 0

const serverName = (id: string) => (id ? fleet.byId(id)?.name ?? id : '')
async function load() {
  const my = ++seq
  busy.value = true; error.value = ''
  try {
    const r = await api.audit({ actor: f.actor.trim() || undefined, server: f.server || undefined, action: f.action || undefined, from: localToInstant(f.from), to: localToInstant(f.to), limit: size.value, offset: offsetOf(page.value, size.value) })
    if (my !== seq) return
    const fix = pageAfterLoad(page.value, r.total, size.value, r.items.length)
    if (fix !== null) { await setPage(fix, true); return }
    rows.value = r.items; total.value = r.total
  } catch (e) { if (my === seq) { error.value = errorMessage(e); rows.value = rows.value ?? [] } } finally { if (my === seq) busy.value = false }
}
function apply() {
  void router.replace({ query: { ...Object.fromEntries(Object.entries(f).filter(([, v]) => v)), } })
}
function reset() { Object.assign(f, { actor: '', server: '', action: '', from: '', to: '' }); apply() }
onMounted(() => { fleet.start(); void load() })
watch(() => [route.query, size.value], load)
// phone: typing applies by itself, the desktop form has a button
let typing: ReturnType<typeof setTimeout> | undefined
watch(() => f.actor, () => { if (!wide.value) { clearTimeout(typing); typing = setTimeout(apply, 300) } })
const hasFilter = () => Object.values(f).some(Boolean)
</script>

<template>
  <section>
    <PageHeader :title="t('audit.title')" :intro="t('audit.intro')" />
    <!-- Phone: who is a search field, the rest a sheet; both apply at once -->
    <div v-if="!wide" class="mb-2 flex items-center gap-2">
      <SearchField id="af-actor" v-model="f.actor" :label="t('audit.actor')" />
      <FilterSheet :count="[f.server, f.action, f.from, f.to].filter(Boolean).length" @clear="reset">
        <div><label class="label" for="af-server">{{ t('audit.server') }}</label>
          <select id="af-server" v-model="f.server" class="input" @change="apply"><option value="">{{ t('audit.anyServer') }}</option><option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ s.name }}</option></select></div>
        <div><label class="label" for="af-action">{{ t('audit.action') }}</label>
          <select id="af-action" v-model="f.action" class="input" @change="apply"><option value="">{{ t('audit.anyAction') }}</option><option v-for="a in AUDIT_ACTIONS" :key="a" :value="a">{{ actionName(a) }}</option></select></div>
        <div><label class="label" for="af-from">{{ t('audit.from') }}</label><input id="af-from" v-model="f.from" class="input" type="datetime-local" @change="apply" /></div>
        <div><label class="label" for="af-to">{{ t('audit.to') }}</label><input id="af-to" v-model="f.to" class="input" type="datetime-local" @change="apply" /></div>
      </FilterSheet>
    </div>
    <form v-else class="card mb-4 grid grid-cols-6 gap-3 p-4" novalidate @submit.prevent="apply">
      <div><label class="label" for="af-actor">{{ t('audit.actor') }}</label><input id="af-actor" v-model="f.actor" class="input" type="text" autocomplete="off" spellcheck="false" /></div>
      <div>
        <label class="label" for="af-server">{{ t('audit.server') }}</label>
        <select id="af-server" v-model="f.server" class="input"><option value="">{{ t('audit.anyServer') }}</option><option v-for="s in fleet.all" :key="s.id" :value="s.id">{{ s.name }}</option></select>
      </div>
      <div>
        <label class="label" for="af-action">{{ t('audit.action') }}</label>
        <select id="af-action" v-model="f.action" class="input"><option value="">{{ t('audit.anyAction') }}</option><option v-for="a in AUDIT_ACTIONS" :key="a" :value="a">{{ actionName(a) }}</option></select>
      </div>
      <div><label class="label" for="af-from">{{ t('audit.from') }}</label><input id="af-from" v-model="f.from" class="input" type="datetime-local" /></div>
      <div><label class="label" for="af-to">{{ t('audit.to') }}</label><input id="af-to" v-model="f.to" class="input" type="datetime-local" /></div>
      <div class="flex items-end gap-2">
        <button type="submit" class="btn btn-primary flex-1" data-testid="audit-apply"><Search :size="18" aria-hidden="true" />{{ t('audit.apply') }}</button>
        <button v-if="hasFilter()" type="button" class="btn" :aria-label="t('audit.reset')" :title="t('audit.reset')" @click="reset"><X :size="18" aria-hidden="true" /></button>
      </div>
    </form>

    <div v-if="error" class="card flex flex-wrap items-center gap-3 p-4" role="alert"><span class="flex-1">{{ error }}</span><button type="button" class="btn" @click="load">{{ t('common.retry') }}</button></div>
    <div v-else-if="!rows" class="flex flex-col gap-2" aria-busy="true"><div v-for="i in 5" :key="i" class="skeleton h-14" /></div>
    <p v-else-if="!rows.length" class="card m-0 p-4 text-muted" role="status">{{ hasFilter() ? t('audit.emptyFiltered') : t('audit.empty') }}</p>
    <ul v-else-if="!wide" class="list" data-testid="audit-list" :aria-busy="busy">
      <li v-for="e in rows" :key="e.id" class="px-3.5 py-2">
        <div class="flex items-baseline gap-2"><span class="min-w-0 flex-1 break-words"><span class="font-semibold">{{ e.actor || t('audit.system') }}</span><span class="text-muted"> · </span><span :title="e.action">{{ actionName(e.action) }}</span></span><time class="row-sub num flex-none" :datetime="e.ts">{{ fmtDateTime(e.ts) }}</time></div>
        <p v-if="e.serverId || e.target || e.detail" class="row-sub m-0 break-words">{{ serverName(e.serverId) }}<template v-if="e.serverId && (e.target || e.detail)"> · </template><MaskedText :text="e.target" /><template v-if="e.detail">{{ e.target ? ' · ' : '' }}<MaskedText :text="e.detail" /></template></p>
      </li>
    </ul>
    <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="audit-list" :aria-busy="busy">
      <li v-for="e in rows" :key="e.id" class="card flex flex-wrap gap-x-4 gap-y-1 p-3">
        <time class="num min-w-0 basis-44 text-muted" :datetime="e.ts">{{ fmtDateTime(e.ts) }}</time>
        <span class="min-w-0 basis-32 font-bold">{{ e.actor || t('audit.system') }}</span>
        <span class="min-w-0 basis-40 font-semibold" :title="e.action">{{ actionName(e.action) }}</span>
        <span class="min-w-0 flex-1 basis-56 break-words">
          <span v-if="e.serverId" class="badge mr-1">{{ serverName(e.serverId) }}</span>
          <span class="mono"><MaskedText :text="e.target" /></span>
          <span v-if="e.detail" class="mono text-muted">{{ e.target ? ' · ' : '' }}<MaskedText :text="e.detail" /></span>
        </span>
      </li>
    </ul>
    <Pager v-if="rows && total > 0" class="mt-4" :page="page" :size="size" :total="total" :shown="rows.length" :busy="busy" id-prefix="audit" @update:page="setPage($event)" @update:size="setSize($event)" />
  </section>
</template>
