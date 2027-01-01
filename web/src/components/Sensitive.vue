<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The only way to show an IP, HWID, UUID or SteamID. With privacy mode on it
// renders a mask: no value in the DOM, no title, no copy button.
import { computed, ref } from 'vue'
import { Check, Copy } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { usePrefs } from '../stores/prefs'
import { MASK } from '../lib/masker'
import { copyText, selectContents } from '../lib/copyText'
import { useToasts } from '../stores/toast'

// `keyed`: the opaque key sent instead of the value (see lib/keys.ts); '' = sent but unknown, undefined = not redacted.
const props = defineProps<{
  value: string
  kind: 'ip' | 'hwid' | 'uuid' | 'steam'
  copy?: boolean
  empty?: string
  keyed?: string
}>()
const { t } = useI18n()
const prefs = usePrefs()
const toasts = useToasts()
const copied = ref(false)
const label = computed(() => t(`sensitive.${props.kind}`))

const valueEl = ref<HTMLElement>()
async function doCopy() {
  if (await copyText(props.value)) {
    copied.value = true
    setTimeout(() => (copied.value = false), 1500)
    return
  }
  // not even the fallback worked: select the value so that it can be copied by hand, and say so
  selectContents(valueEl.value)
  toasts.info(t('sensitive.copyManual'))
}
</script>

<template>
  <span v-if="!value && keyed" class="badge" :data-testid="`known-${kind}`"
    ><span class="sr-only">{{ label }}: </span>{{ t('sensitive.known') }}</span
  >
  <span v-else-if="!value && keyed === ''" class="text-muted">{{ t('sensitive.unknown') }}</span>
  <span v-else-if="!value" class="text-muted">{{ empty ?? '–' }}</span>
  <span
    v-else-if="prefs.privacy"
    class="mono select-none text-muted"
    role="img"
    :aria-label="t('sensitive.hidden', { kind: label })"
    >{{ MASK }}</span
  >
  <span v-else class="inline-flex items-center gap-1 align-middle">
    <span ref="valueEl" class="mono break-all">{{ value }}</span>
    <button
      v-if="copy"
      type="button"
      class="btn btn-ghost btn-sm !min-h-7 !min-w-7 !px-1"
      :aria-label="t('sensitive.copy', { kind: label })"
      @click.stop="doCopy"
    >
      <Check v-if="copied" :size="14" aria-hidden="true" /><Copy v-else :size="14" aria-hidden="true" />
    </button>
  </span>
</template>
