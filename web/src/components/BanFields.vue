<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script lang="ts">
// The ban form fields shared by banning a live player and banning from the history.
import type { ChosenIds } from '../lib/banIds'
import type { BanReach } from '../api'
export interface BanOptions {
  duration: number
  reach: BanReach
  tags: string[]
  ids: ChosenIds
}
export const BAN_REASONS = ['teamkilling', 'spam', 'abuse', 'cheating', 'afk', 'rules'] as const
export const BAN_DURATIONS = [
  { v: 60, k: 'h1' },
  { v: 1440, k: 'd1' },
  { v: 10080, k: 'd7' },
  { v: 43200, k: 'd30' },
  { v: 0, k: 'perm' },
] as const
</script>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriangleAlert } from 'lucide-vue-next'
import Sensitive from './Sensitive.vue'
import { canBanBy, ID_KEYS, type KnownIds } from '../lib/banIds'
import ReachPicker from './ReachPicker.vue'
import HelpTip from './HelpTip.vue'

// `redacted`: the account may not see identifier values; they show as known or unknown and the server resolves them.
const props = defineProps<{
  options: BanOptions
  scopeCount: number
  idPrefix: string
  note?: string
  known: KnownIds
  redacted?: boolean
}>()
const reason = defineModel<string>('reason', { required: true })
const { t } = useI18n()
const KIND = { hwid: 'hwid', steamId: 'steam', uuid: 'uuid', ip: 'ip' } as const
const LABEL = { hwid: 'banBy.hwid', steamId: 'banBy.steamId', uuid: 'banBy.uuid', ip: 'banBy.ip' } as const
const none = computed(() => !canBanBy(props.options.ids, props.known))
/** Only the IP is known: say why the other rows are off. */
const ipOnly = computed(() => !!props.known.ip && !props.known.hwid && !props.known.steamId && !props.known.uuid)
</script>

<template>
  <div>
    <label class="label" :for="`${idPrefix}-reason`">{{ t('players.reason') }}</label>
    <input
      :id="`${idPrefix}-reason`"
      v-model="reason"
      class="input"
      autocomplete="off"
      required
      :aria-describedby="`${idPrefix}-reason-hint`"
    />
    <p v-if="!reason.trim()" :id="`${idPrefix}-reason-hint`" class="hint">{{ t('players.reasonRequired') }}</p>
    <div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-3" role="group" :aria-label="t('players.reasonChoices')">
      <button
        v-for="r in BAN_REASONS"
        :key="r"
        type="button"
        class="chip justify-center !whitespace-normal text-center"
        :aria-pressed="reason === t(`players.reason_${r}`)"
        @click="reason = t(`players.reason_${r}`)"
      >
        {{ t(`players.reason_${r}`) }}
      </button>
    </div>
  </div>
  <fieldset class="m-0 border-0 p-0">
    <legend class="label">{{ t('players.duration') }}</legend>
    <div class="grid grid-cols-3 gap-2 sm:grid-cols-5">
      <button
        v-for="d in BAN_DURATIONS"
        :key="d.k"
        type="button"
        class="chip justify-center !whitespace-normal text-center"
        :aria-pressed="options.duration === d.v"
        @click="options.duration = d.v"
      >
        {{ t(`duration.${d.k}`) }}
      </button>
    </div>
  </fieldset>
  <!-- several players at once have no list of identifiers to tick -->
  <slot name="ids"
    ><fieldset
      class="m-0 flex flex-col gap-1 rounded-xl border border-border p-3"
      :aria-describedby="`${idPrefix}-by-hint`"
    >
      <legend class="label px-1">{{ t('banBy.title') }}</legend>
      <div class="flex flex-wrap items-center gap-x-1">
        <p :id="`${idPrefix}-by-hint`" class="m-0 min-w-0 flex-1 text-muted">{{ t('banBy.hint') }}</p>
        <HelpTip :label="t('banBy.helpLabel')" :text="t('banBy.help')" />
      </div>
      <p v-if="ipOnly" class="m-0 text-muted">{{ t('banBy.ipOnly') }}</p>
      <label
        v-for="k in ID_KEYS"
        :key="k"
        class="check flex-wrap !items-start gap-y-0 py-1"
        :class="known[k] ? '' : 'cursor-not-allowed opacity-70'"
        :data-testid="`by-${k}`"
      >
        <input v-model="options.ids[k]" type="checkbox" :disabled="!known[k]" class="mt-1" />
        <span class="min-w-0 flex-1"
          ><span class="font-semibold">{{ t(LABEL[k]) }}</span>
          <span class="ms-2 inline-block align-middle"
            ><Sensitive v-if="!redacted" :value="known[k]" :kind="KIND[k]" :empty="t('banBy.unknown')" />
            <span v-else-if="known[k]" class="badge">{{ t('sensitive.known') }}</span><span v-else class="text-muted">{{
              t('banBy.unknown')
            }}</span></span
          ></span
        >
      </label>
      <p v-if="options.ids.ip" class="m-0 flex items-start gap-2 text-warn" role="status">
        <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('banBy.ipHint') }}
      </p>
      <p v-if="none" class="field-error m-0" role="alert" :data-testid="`${idPrefix}-by-error`">
        {{ t('banBy.needOne') }}
      </p>
    </fieldset></slot
  >
  <ReachPicker :options="options" :scope-count="scopeCount" />
  <p class="m-0 flex items-start gap-2 text-muted">
    <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" />{{ note ?? t('players.banNote') }}
  </p>
</template>
