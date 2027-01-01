<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Something the server shows once and keeps only as a hash: recovery codes, an API token.
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, TriangleAlert } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import { useToasts } from '../stores/toast'
import { copyText, selectContents } from '../lib/copyText'

const props = defineProps<{
  modelValue: boolean
  title: string
  intro: string
  warning: string
  lines: string[]
  extra?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; closed: [] }>()
const { t } = useI18n()
const toasts = useToasts()
const copied = ref(false)
const box = ref<HTMLElement>()
async function copy() {
  if (!(await copyText(props.lines.join('\n')))) {
    selectContents(box.value)
    toasts.info(t('invite.copyManual'))
    return
  }
  copied.value = true
  toasts.ok(t('secret.copied'))
}
</script>

<template>
  <Dialog
    :model-value="modelValue"
    :title="title"
    @update:model-value="emit('update:modelValue', $event)"
    @closed="emit('closed')"
  >
    <div class="flex flex-col gap-3">
      <p class="m-0">{{ intro }}</p>
      <pre
        ref="box"
        class="card m-0 select-all overflow-x-auto whitespace-pre-wrap break-all p-3 mono"
        data-testid="secret-lines"
        tabindex="0"
        >{{ lines.join('\n') }}</pre>
      <button type="button" class="btn self-start" data-testid="secret-copy" @click="copy">
        <Check v-if="copied" :size="18" aria-hidden="true" /><Copy v-else :size="18" aria-hidden="true" />{{
          copied ? t('secret.copied') : t('secret.copy')
        }}
      </button>
      <pre
        v-if="extra"
        class="card m-0 overflow-x-auto whitespace-pre-wrap break-all p-3 mono text-sm"
        data-testid="secret-extra"
        tabindex="0"
        >{{ extra }}</pre>
      <p class="m-0 flex items-start gap-2 text-warn">
        <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{ warning }}</span>
      </p>
    </div>
    <template #footer>
      <button type="button" class="btn btn-primary" data-testid="secret-done" @click="emit('update:modelValue', false)">
        {{ t('secret.saved') }}
      </button>
    </template>
  </Dialog>
</template>
