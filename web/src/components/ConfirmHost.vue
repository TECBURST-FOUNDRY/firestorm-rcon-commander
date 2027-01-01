<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import { dropSecondClick, heldEnter } from '../lib/bulk'
import { CAREFUL_MS, confirmState } from './confirm'

const { t } = useI18n()
const waiting = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
watch(
  () => [confirmState.open, confirmState.opts] as const,
  ([open]) => {
    clearTimeout(timer)
    waiting.value = open && !!confirmState.opts?.careful
    if (waiting.value)
      timer = setTimeout(() => {
        waiting.value = false
      }, CAREFUL_MS)
  },
  { flush: 'sync' },
)
onBeforeUnmount(() => clearTimeout(timer))
function done(v: boolean) {
  confirmState.open = false
  confirmState.resolve?.(v)
  confirmState.resolve = null
}
</script>

<template>
  <Dialog
    :model-value="confirmState.open"
    :title="confirmState.opts?.title ?? ''"
    @update:model-value="(v) => !v && done(false)"
    @keydown.capture="heldEnter($event) && $event.preventDefault()"
    @click.capture="dropSecondClick"
  >
    <p v-if="confirmState.opts?.body" class="m-0 text-base">{{ confirmState.opts.body }}</p>
    <template #footer>
      <button
        type="button"
        class="btn"
        :data-autofocus="confirmState.opts?.careful ? '' : undefined"
        @click="done(false)"
      >
        {{ t('common.cancel') }}
      </button>
      <button
        type="button"
        class="btn"
        :class="confirmState.opts?.danger ? 'btn-danger' : 'btn-primary'"
        :disabled="waiting"
        :data-autofocus="confirmState.opts?.careful ? undefined : ''"
        data-testid="confirm-yes"
        @click="done(true)"
      >
        {{ confirmState.opts?.confirmLabel }}
      </button>
    </template>
  </Dialog>
</template>
