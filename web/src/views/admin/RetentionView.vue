<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// How long the player history keeps identifiers (IP, HWID, SteamID, UUID). It lived on the configuration file page; privacy
// has its own place in the admin menu. The value and the "set by the file" lock come from GET /api/config like before.
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { api } from '../../api'
import { errorMessage } from '../../i18n'
import { readRetention } from '../../lib/retention'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const toasts = useToasts()
const loaded = ref(false)
const loadError = ref('')
const owned = ref(false)
const broken = ref('') // the stored value that keeps everything locked
const retention = ref<string | number>('0') // Vue makes a number of what is typed into a number field
const retentionError = ref('')
const busy = ref(false)
const saveLabel = computed(() => t('config.retentionSave'))

async function load() {
  loadError.value = ''
  try {
    const a = await api.config()
    retention.value = String(a.retentionDays)
    owned.value = (a.owned ?? []).includes('identifierRetentionDays')
    broken.value = a.brokenState ?? ''
    loaded.value = true
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(load)

async function save() {
  retentionError.value = ''
  const days = readRetention(retention.value)
  if (days === null) {
    retentionError.value = t('config.retentionInvalid')
    return
  }
  busy.value = true
  try {
    const r = await api.setRetention(days)
    retention.value = String(r.retentionDays)
    toasts.ok(t('config.retentionSaved'))
  } catch (e) {
    retentionError.value = errorMessage(e)
    if ((e as { code?: string }).code === 'managed_by_config') await load()
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="mx-auto flex max-w-4xl flex-col gap-3 lg:gap-5">
    <PageHeader flush :title="t('nav.retention')" :intro="t('config.retentionHint')" />
    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
      <span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">
        {{ t('common.retry') }}
      </button>
    </div>
    <div v-else-if="!loaded" class="skeleton h-40" aria-busy="true" />
    <form v-else class="card flex flex-col gap-2 p-4" novalidate data-testid="config-retention" @submit.prevent="save">
      <h2 class="m-0 flex flex-wrap items-center gap-x-3 gap-y-1 text-lg font-bold">
        {{ t('config.retention') }}<ManagedBadge v-if="owned && !broken" id="managed-retention" />
      </h2>
      <p v-if="broken" id="managed-retention" class="m-0 max-w-prose text-warn" role="alert" data-testid="state-broken">
        {{ t('errors.config_state_broken', { key: broken }) }}
      </p>
      <div class="max-w-xs">
        <label class="label" for="retention-days">{{ t('config.retentionLabel') }}</label>
        <input
          id="retention-days"
          v-model="retention"
          class="input num"
          type="number"
          inputmode="numeric"
          min="0"
          max="3650"
          step="1"
          :disabled="owned"
          :aria-describedby="owned ? 'managed-retention' : undefined"
          :aria-invalid="!!retentionError"
        />
        <p v-if="retentionError" class="field-error" role="alert">{{ retentionError }}</p>
      </div>
      <button
        type="submit"
        class="btn self-start"
        :disabled="owned || busy"
        :aria-describedby="owned ? 'managed-retention' : undefined"
        data-testid="retention-save"
      >
        {{ saveLabel }}
      </button>
    </form>
  </section>
</template>
