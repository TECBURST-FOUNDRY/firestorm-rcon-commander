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
import ErasePlayerDialog from '../../components/ErasePlayerDialog.vue'
import { Eraser } from 'lucide-vue-next'
import { detectKind, ERASE_KINDS } from '../../lib/erase'
import { useAuth, PERM } from '../../stores/auth'
import type { EraseKind } from '../../api'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { api } from '../../api'
import { errorMessage } from '../../i18n'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const toasts = useToasts()
const auth = useAuth()
// two permissions meet here: the retention setting (auth.manage) and removing a person (players.erase)
const canRetention = computed(() => auth.canGlobal(PERM.authManage))
const canErase = computed(() => auth.canGlobal(PERM.erase))
const eraser = ref<InstanceType<typeof ErasePlayerDialog>>()
const kind = ref<EraseKind>('steamId')
const kindTouched = ref(false)
const value = ref('')
const valueError = ref('')
function onValue() { valueError.value = ''; const k = detectKind(value.value); if (k && !kindTouched.value) kind.value = k }
function lookUp() {
  const v = value.value.trim()
  if (!v) { valueError.value = t('errors.field_value'); return }
  eraser.value?.show({ kind: kind.value, value: v }, '')
}
const loaded = ref(false)
const loadError = ref('')
const owned = ref(false)
const retention = ref('0')
const retentionError = ref('')
const busy = ref(false)
const saveLabel = computed(() => t('config.retentionSave'))

async function load() {
  loadError.value = ''
  try {
    const a = await api.config()
    retention.value = String(a.retentionDays)
    owned.value = (a.owned ?? []).includes('identifierRetentionDays')
    loaded.value = true
  } catch (e) { loadError.value = errorMessage(e) }
}
onMounted(() => { if (canRetention.value) void load(); else loaded.value = true })

async function save() {
  retentionError.value = ''
  const v = retention.value.trim()
  if (!/^\d{1,4}$/.test(v) || +v > 3650) { retentionError.value = t('config.retentionInvalid'); return }
  busy.value = true
  try {
    const r = await api.setRetention(+v)
    retention.value = String(r.retentionDays)
    toasts.ok(t('config.retentionSaved'))
  } catch (e) { retentionError.value = errorMessage(e); if ((e as { code?: string }).code === 'managed_by_config') await load() } finally { busy.value = false }
}
</script>

<template>
  <section class="mx-auto flex max-w-4xl flex-col gap-3 lg:gap-5">
    <PageHeader flush :title="t('nav.retention')" :intro="canRetention ? t('config.retentionHint') : t('erase.cardIntro')" />
    <template v-if="canRetention">
    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert"><span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">{{ t('common.retry') }}</button></div>
    <div v-else-if="!loaded" class="skeleton h-40" aria-busy="true" />
    <form v-else class="card flex flex-col gap-2 p-4" novalidate data-testid="config-retention" @submit.prevent="save">
      <h2 class="m-0 flex flex-wrap items-center gap-x-3 gap-y-1 text-lg font-bold">{{ t('config.retention') }}<ManagedBadge v-if="owned" id="managed-retention" /></h2>
      <div class="max-w-xs">
        <label class="label" for="retention-days">{{ t('config.retentionLabel') }}</label>
        <input
          id="retention-days" v-model="retention" class="input num" type="number" inputmode="numeric" min="0" max="3650" step="1"
          :disabled="owned" :aria-describedby="owned ? 'managed-retention' : undefined" :aria-invalid="!!retentionError"
        />
        <p v-if="retentionError" class="field-error" role="alert">{{ retentionError }}</p>
      </div>
      <button type="submit" class="btn self-start" :disabled="owned || busy" :aria-describedby="owned ? 'managed-retention' : undefined" data-testid="retention-save">{{ saveLabel }}</button>
    </form>
    </template>

    <form v-if="canErase" class="card flex flex-col gap-3 p-4" novalidate autocomplete="off" data-testid="erase-typed" @submit.prevent="lookUp">
      <h2 class="m-0 text-lg font-bold">{{ t('erase.title') }}</h2>
      <p v-if="canRetention" class="note !mt-0 max-w-prose">{{ t('erase.cardIntro') }}</p>
      <fieldset class="m-0 flex flex-wrap gap-x-4 gap-y-1 border-0 p-0">
        <legend class="fld-label">{{ t('erase.kind') }}</legend>
        <label v-for="k in ERASE_KINDS" :key="k" class="check !min-h-[var(--tap)]"><input v-model="kind" type="radio" name="erase-kind" :value="k" :data-testid="`erase-kind-${k}`" @change="kindTouched = true" /><span>{{ t(`erase.kind_${k}`) }}</span></label>
      </fieldset>
      <div class="max-w-xl">
        <label class="fld-label" for="erase-value">{{ t('erase.value') }}</label>
        <input id="erase-value" v-model="value" class="input mono" type="text" autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="128" :aria-invalid="!!valueError" aria-describedby="erase-value-h" data-testid="erase-value" @input="onValue" />
        <p v-if="valueError" class="note-error" role="alert">{{ valueError }}</p>
        <p id="erase-value-h" class="note">{{ t('erase.valueHint') }}</p>
      </div>
      <button type="submit" class="btn self-start" data-testid="erase-lookup"><Eraser :size="18" aria-hidden="true" />{{ t('erase.lookUp') }}</button>
    </form>
    <ErasePlayerDialog v-if="canErase" ref="eraser" />
  </section>
</template>
