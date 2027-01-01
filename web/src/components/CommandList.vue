<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Searchable list of the game's commands. Descriptions are shown as text when `describe` is set
// (phone: no hover) and always as tooltip and for screen readers.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Search, ShieldAlert, X } from 'lucide-vue-next'
import type { CommandHelp } from '../api'
import { filterCommands, isRiskyName } from '../lib/commands'

const props = defineProps<{ commands: CommandHelp[] | null; error?: boolean; describe?: boolean; idPrefix: string }>()
const emit = defineEmits<{ pick: [CommandHelp]; retry: [] }>()
const { t } = useI18n()
const q = ref('')
const shown = computed(() => filterCommands(props.commands ?? [], q.value))
</script>

<template>
  <div class="flex min-h-0 flex-auto flex-col gap-2">
    <div class="relative">
      <Search
        :size="18"
        class="pointer-events-none absolute start-3 top-1/2 -translate-y-1/2 text-muted"
        aria-hidden="true"
      />
      <label class="sr-only" :for="`${idPrefix}-q`">{{ t('commands.search') }}</label>
      <input
        :id="`${idPrefix}-q`"
        v-model="q"
        type="search"
        class="input !ps-10 !pe-10 [&::-webkit-search-cancel-button]:hidden"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        :placeholder="t('commands.search')"
      />
      <button
        v-if="q"
        type="button"
        class="btn btn-ghost btn-icon absolute end-0 top-0"
        :aria-label="t('common.clear')"
        @click="q = ''"
      >
        <X :size="18" aria-hidden="true" />
      </button>
    </div>
    <p v-if="error" class="field-error m-0" role="alert">
      {{ t('commands.failed') }}
      <button type="button" class="btn btn-sm ms-2" @click="emit('retry')">{{ t('common.retry') }}</button>
    </p>
    <div v-else-if="!commands" class="grid gap-1.5" aria-busy="true">
      <div v-for="i in 6" :key="i" class="skeleton h-10" />
    </div>
    <p v-else-if="!shown.length" class="m-0 py-4 text-center text-muted">{{ t('commands.none') }}</p>
    <template v-else>
      <p class="m-0 text-muted" role="status" aria-live="polite">
        {{ t('commands.count', { n: shown.length }, shown.length) }}
      </p>
      <ul class="m-0 min-h-0 flex-auto list-none overflow-y-auto overscroll-contain p-0" data-testid="command-list">
        <li v-for="c in shown" :key="c.name">
          <button
            type="button"
            class="flex min-h-11 w-full flex-col items-start justify-center gap-0.5 rounded-lg bg-transparent px-2 py-1.5 text-start hover:bg-surface-2"
            :title="c.help ? (c.syntax ? `${c.help}\n${c.syntax}` : c.help) : undefined"
            :data-risky="isRiskyName(c.name) || undefined"
            @click="emit('pick', c)"
          >
            <span class="flex w-full items-center gap-1.5">
              <span class="mono font-bold">{{ bidiSafe(c.name) }}</span>
              <span v-if="isRiskyName(c.name)" class="badge badge-warn"
                ><ShieldAlert :size="14" aria-hidden="true" />{{ t('commands.risky') }}</span
              >
            </span>
            <span v-if="c.help" :class="describe ? 'text-muted' : 'sr-only'" dir="auto">{{ bidiSafe(c.help) }}</span>
            <span v-if="describe && c.syntax" class="mono break-words text-muted">{{ c.syntax }}</span>
          </button>
        </li>
      </ul>
    </template>
  </div>
</template>
