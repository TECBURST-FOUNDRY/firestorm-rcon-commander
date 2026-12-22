<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import { confirmState } from './confirm'

const { t } = useI18n()
function done(v: boolean) {
  confirmState.open = false
  confirmState.resolve?.(v)
  confirmState.resolve = null
}
</script>

<template>
  <Dialog :model-value="confirmState.open" :title="confirmState.opts?.title ?? ''" @update:model-value="(v) => !v && done(false)">
    <p v-if="confirmState.opts?.body" class="m-0 text-base">{{ confirmState.opts.body }}</p>
    <template #footer>
      <button type="button" class="btn" @click="done(false)">{{ t('common.cancel') }}</button>
      <button type="button" class="btn" :class="confirmState.opts?.danger ? 'btn-danger' : 'btn-primary'" data-autofocus @click="done(true)">
        {{ confirmState.opts?.confirmLabel }}
      </button>
    </template>
  </Dialog>
</template>
