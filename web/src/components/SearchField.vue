<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { Search, X } from 'lucide-vue-next'

defineProps<{ id: string; label: string }>()
const q = defineModel<string>({ required: true })
const { t } = useI18n()
</script>

<template>
  <div class="relative min-w-0 flex-1">
    <Search
      :size="17"
      class="pointer-events-none absolute start-2.5 top-1/2 -translate-y-1/2 text-muted"
      aria-hidden="true"
    />
    <label class="sr-only" :for="id">{{ label }}</label>
    <input
      :id="id"
      v-model="q"
      type="search"
      class="input !min-h-[var(--ctl)] !py-0 !ps-9 !pe-9 [&::-webkit-search-cancel-button]:hidden"
      autocomplete="off"
      autocapitalize="off"
      spellcheck="false"
      enterkeyhint="search"
      :placeholder="label"
    />
    <button
      v-if="q"
      type="button"
      class="btn btn-ghost btn-icon absolute end-0 top-0"
      :aria-label="t('common.clear')"
      @click="q = ''"
    >
      <X :size="17" aria-hidden="true" />
    </button>
  </div>
</template>
