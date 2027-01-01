<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The open row beside its table. Not modal: the table stays in use. Escape closes it; the page puts the focus back.
import { bidiSafe } from '../i18n/bidi'
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { X } from 'lucide-vue-next'

defineProps<{ title: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const head = ref<HTMLElement>()
defineExpose({ focus: () => head.value?.focus({ preventScroll: true }) })
</script>

<template>
  <aside
    class="flex min-h-0 w-[clamp(360px,28vw,480px)] flex-none flex-col overflow-hidden rounded-lg border border-border bg-surface text-[14px]"
    :aria-label="bidiSafe(title)"
    data-testid="detail-pane"
    @keydown.esc="!$event.defaultPrevented && emit('close')"
  >
    <header class="flex h-[40px] flex-none items-center gap-2 border-b border-border ps-[12px] pe-[4px]">
      <h2 ref="head" tabindex="-1" class="min-w-0 flex-1 truncate text-[16px] font-bold" dir="auto">
        {{ bidiSafe(title) }}
      </h2>
      <button
        type="button"
        class="ctl ctl-icon ctl-ghost"
        :aria-label="t('common.close')"
        data-testid="pane-close"
        @click="emit('close')"
      >
        <X :size="18" aria-hidden="true" />
      </button>
    </header>
    <div class="flex min-h-0 flex-auto flex-col gap-[14px] overflow-y-auto p-[12px]"><slot /></div>
  </aside>
</template>
