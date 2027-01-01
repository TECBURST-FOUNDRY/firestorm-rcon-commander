<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  browserZone,
  isTimeFormat,
  isValidZone,
  listTimeZones,
  setTimeFormat,
  setTimeZone,
  timePrefs,
} from '../lib/format'
import { usePrefs } from '../stores/prefs'

const props = defineProps<{ idPrefix: string }>()
const { t } = useI18n()
const prefs = usePrefs()

const mode = computed(() => (timePrefs.zone === 'local' ? 'local' : timePrefs.zone === 'UTC' ? 'utc' : 'other'))
const draft = ref(mode.value === 'other' ? timePrefs.zone : '')
const zones = listTimeZones()
const invalid = computed(() => draft.value !== '' && !zones.includes(draft.value) && !isValidZone(draft.value))

watch(
  () => timePrefs.zone,
  (z) => {
    if (z !== 'local' && z !== 'UTC') draft.value = z
  },
)

function onFormat(e: Event) {
  const v = (e.target as HTMLSelectElement).value
  if (isTimeFormat(v)) setTimeFormat(v)
}
function onMode(e: Event) {
  const v = (e.target as HTMLSelectElement).value
  if (v === 'local') {
    draft.value = ''
    setTimeZone('local')
  } else if (v === 'utc') {
    draft.value = ''
    setTimeZone('UTC')
  } else {
    draft.value = browserZone()
    setTimeZone(draft.value)
  }
}
function onDraft() {
  if (mode.value !== 'other') return
  const v = draft.value.trim()
  if (v && isValidZone(v) && v !== 'local') setTimeZone(v)
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <div>
      <label class="label" :for="`${props.idPrefix}-th`">{{ t('menu.theme') }}</label>
      <select :id="`${props.idPrefix}-th`" v-model="prefs.themeMode" class="input">
        <option value="auto">{{ t('menu.themeAuto') }}</option>
        <option value="light">{{ t('menu.themeNameLight') }}</option>
        <option value="dark">{{ t('menu.themeNameDark') }}</option>
      </select>
    </div>
    <div>
      <label class="label" :for="`${props.idPrefix}-tf`">{{ t('menu.timeFormat') }}</label>
      <select :id="`${props.idPrefix}-tf`" class="input" :value="timePrefs.format" @change="onFormat">
        <option value="24">{{ t('menu.time24') }}</option>
        <option value="12">{{ t('menu.time12') }}</option>
        <option value="auto">{{ t('menu.timeAuto') }}</option>
      </select>
    </div>
    <div>
      <label class="label" :for="`${props.idPrefix}-tz`">{{ t('menu.timeZone') }}</label>
      <select :id="`${props.idPrefix}-tz`" class="input" :value="mode" @change="onMode">
        <option value="local">{{ t('menu.zoneLocal') }}</option>
        <option value="utc">{{ t('menu.zoneUtc') }}</option>
        <option value="other">{{ t('menu.zoneOther') }}</option>
      </select>
      <template v-if="mode === 'other'">
        <input
          :id="`${props.idPrefix}-tzs`"
          v-model="draft"
          class="input mt-2"
          type="text"
          :list="`${props.idPrefix}-tzl`"
          :placeholder="t('menu.zoneSearch')"
          :aria-label="t('menu.zoneSearch')"
          :aria-invalid="invalid"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          @input="onDraft"
          @change="onDraft"
        />
        <datalist :id="`${props.idPrefix}-tzl`"><option v-for="z in zones" :key="z" :value="z" /></datalist>
        <p v-if="invalid" class="field-error" role="alert">{{ t('menu.zoneInvalid') }}</p>
      </template>
    </div>
  </div>
</template>
