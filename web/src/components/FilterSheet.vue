<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Phone: everything that narrows or sorts a list sits behind one icon; its number says how many filters are on.
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { SlidersHorizontal } from 'lucide-vue-next'
import Dialog from './Dialog.vue'

defineProps<{ count?: number }>()
const emit = defineEmits<{ clear: [] }>()
const { t } = useI18n()
const open = ref(false)
</script>

<template>
  <button
    type="button"
    class="btn btn-icon flex-none"
    :aria-label="count ? `${t('fleet.filters')} (${count})` : t('fleet.filters')"
    :title="t('fleet.filters')"
    aria-haspopup="dialog"
    data-testid="filter-open"
    @click="open = true"
  >
    <SlidersHorizontal :size="18" aria-hidden="true" /><span
      v-if="count"
      class="num absolute -end-1.5 -top-1.5 grid h-5 min-w-5 place-items-center rounded-full bg-accent px-1 text-[12px] font-bold text-accent-fg"
      aria-hidden="true"
      >{{ count }}</span
    >
  </button>
  <Dialog v-model="open" :title="t('fleet.filters')">
    <div class="grid gap-4"><slot /></div>
    <template #footer>
      <button v-if="count" type="button" class="btn me-auto" @click="emit('clear')">
        {{ t('fleet.clearFilters') }}
      </button>
      <button type="button" class="btn btn-primary" @click="open = false">{{ t('common.done') }}</button>
    </template>
  </Dialog>
</template>
