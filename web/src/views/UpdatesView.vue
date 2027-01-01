<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../components/PageHeader.vue'
import { useWide } from '../lib/useMedia'
import { CheckCircle2, ChevronRight, Loader2, RefreshCw, TriangleAlert } from 'lucide-vue-next'
import { api, type UpdateStatus } from '../api'
import { errorMessage } from '../i18n'
import { fmtRelative } from '../lib/format'
import { useFleet } from '../stores/fleet'
import { useToasts } from '../stores/toast'

const { t } = useI18n()
const wide = useWide()
const fleet = useFleet()
const toasts = useToasts()
const status = ref<UpdateStatus | null>(null)
const error = ref('')
const checking = ref(false)

async function load() {
  error.value = ''
  try {
    status.value = await api.updates()
  } catch (e) {
    error.value = errorMessage(e)
  }
}
async function check() {
  checking.value = true
  try {
    status.value = await api.checkUpdates()
    toasts.ok(t('updates.checked'))
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    checking.value = false
  }
}
onMounted(load)
const outdated = computed(() =>
  (status.value?.servers ?? [])
    .filter((s) => s.outdated)
    .map((s) => ({ ...s, srv: fleet.byId(s.id) }))
    .sort((a, b) => (a.srv?.name ?? a.id).localeCompare(b.srv?.name ?? b.id, undefined, { numeric: true })),
)
const total = computed(() => status.value?.servers.length ?? 0)
</script>

<template>
  <section class="mx-auto max-w-4xl">
    <PageHeader
      :title="t('nav.updates')"
      :intro="t('updates.intro', { tab: t('tabs.service') })"
      :action="t('updates.check')"
      :icon="checking ? Loader2 : RefreshCw"
      :busy="checking"
      @action="check"
    />
    <p v-if="error" class="field-error" role="alert">
      {{ error }} <button type="button" class="btn btn-sm ms-2" @click="load">{{ t('common.retry') }}</button>
    </p>
    <div v-if="!status && !error" class="grid gap-3" aria-busy="true">
      <div class="skeleton h-28" />
      <div class="skeleton h-48" />
    </div>
    <template v-else-if="status && !wide">
      <div class="list mb-4">
        <div class="row row-2 !cursor-default">
          <span class="min-w-0 flex-1"
            ><span class="row-title block" dir="auto">{{ bidiSafe(status.latest?.name ?? t('updates.unknown')) }}</span
            ><span v-if="status.latest" class="row-sub num block"
              >{{ t('updates.build') }} {{ status.latest.build }} ·
              {{ t('updates.checkedAt', { when: fmtRelative(status.latest.checkedAt) }) }}</span
            ></span
          ><CheckCircle2 v-if="!outdated.length" :size="20" class="row-end !text-ok" aria-hidden="true" />
        </div>
        <p v-if="status.error" class="row-sub m-0 flex items-start gap-2 px-3.5 py-2 !text-danger-text" role="alert">
          <TriangleAlert :size="16" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('updates.fetchFailed') }}
        </p>
      </div>
      <h2 class="list-head">
        {{ t('updates.outdated') }} <span class="num">{{ outdated.length }}/{{ total }}</span>
      </h2>
      <p v-if="!outdated.length" class="card m-0 px-3.5 py-3 text-ok">{{ t('updates.allCurrent') }}</p>
      <ul v-else class="list">
        <li v-for="s in outdated" :key="s.id">
          <RouterLink :to="`/servers/${s.id}/service`" class="row"
            ><span class="row-title min-w-0 flex-1 truncate" dir="auto">{{ bidiSafe(s.srv?.name ?? s.id) }}</span
            ><span class="num text-muted">{{ s.build ? `${t('updates.build')} ${s.build}` : '–' }}</span
            ><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true"
          /></RouterLink>
        </li>
      </ul>
    </template>
    <template v-else-if="status">
      <div class="card mb-3 p-5">
        <div class="text-muted">{{ t('updates.latest') }}</div>
        <template v-if="status.latest">
          <div class="text-2xl sm:text-3xl font-extrabold leading-tight" dir="auto">
            {{ bidiSafe(status.latest.name) }}
          </div>
          <div class="text-muted">
            <span class="num">{{ t('updates.build') }} {{ status.latest.build }}</span> ·
            {{ t('updates.checkedAt', { when: fmtRelative(status.latest.checkedAt) }) }}
          </div>
        </template>
        <div v-else class="text-lg font-bold">{{ t('updates.unknown') }}</div>
        <p v-if="status.error" class="m-0 mt-2 flex items-start gap-2 text-danger-text" role="alert">
          <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('updates.fetchFailed') }}
        </p>
      </div>
      <div class="card p-4">
        <h2 class="mb-3 flex items-center gap-2 text-lg font-bold">
          {{ t('updates.outdated') }}
          <span class="badge num" :class="outdated.length ? 'badge-warn' : 'badge-ok'"
            >{{ outdated.length }}/{{ total }}</span
          >
        </h2>
        <p v-if="!outdated.length" class="m-0 flex items-center gap-2 text-ok">
          <CheckCircle2 :size="20" aria-hidden="true" />{{ t('updates.allCurrent') }}
        </p>
        <ul v-else class="m-0 grid list-none grid-cols-1 gap-1.5 p-0 md:grid-cols-2">
          <li v-for="s in outdated" :key="s.id" class="min-w-0">
            <RouterLink
              :to="`/servers/${s.id}/service`"
              class="flex min-h-12 items-center gap-3 rounded-xl border border-border px-3 py-1.5 no-underline hover:bg-surface-2"
            >
              <span class="min-w-0 flex-1 truncate font-bold text-text" dir="auto">{{
                bidiSafe(s.srv?.name ?? s.id)
              }}</span>
              <span class="num text-muted">{{ s.build ?? '–' }}</span><span
                class="inline-block text-muted rtl:-scale-x-100"
                aria-hidden="true"
                >→</span
              ><span class="num font-semibold text-ok">{{ status.latest?.build }}</span>
            </RouterLink>
          </li>
        </ul>
      </div>
    </template>
  </section>
</template>
