<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { useI18n } from 'vue-i18n'
import type { ConfigProblem } from '../api'
import { placeOf } from '../lib/configText'

/**
 * Findings in a configuration file. `message` and `hint` are English text from the server (the file is written by
 * the host) and are shown verbatim; everything around them is translated. With `jump` every finding that names a
 * place is a button that moves the cursor of the editor there.
 */
defineProps<{ problems: ConfigProblem[]; jump?: boolean }>()
const emit = defineEmits<{ goto: [ConfigProblem] }>()
const { t } = useI18n()
</script>

<template>
  <ul class="m-0 flex list-none flex-col gap-1 p-0">
    <li v-for="(p, i) in problems" :key="i">
      <button
        v-if="jump && p.line > 0"
        type="button"
        class="problem"
        :aria-label="t('config.goto', { place: placeOf(p) })"
        data-testid="problem"
        @click="emit('goto', p)"
      >
        <span class="mono shrink-0 font-semibold">{{ placeOf(p) }}</span>
        <span class="min-w-0 flex-1"
          ><span class="block break-words" dir="auto">{{ bidiSafe(p.message) }}</span
          ><span v-if="p.hint" class="block break-words text-muted" dir="auto">{{ bidiSafe(p.hint) }}</span></span
        >
      </button>
      <div v-else class="problem problem-static" data-testid="problem">
        <span class="mono shrink-0 font-semibold">{{ placeOf(p) || t('config.noPlace') }}</span>
        <span class="min-w-0 flex-1"
          ><span class="block break-words" dir="auto">{{ bidiSafe(p.message) }}</span
          ><span v-if="p.hint" class="block break-words text-muted" dir="auto">{{ bidiSafe(p.hint) }}</span></span
        >
      </div>
    </li>
  </ul>
</template>

<style scoped>
.problem {
  display: flex;
  width: 100%;
  gap: 0.75rem;
  align-items: flex-start;
  text-align: start;
  min-height: 44px;
  padding: 0.5rem 0.75rem;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text);
  font: inherit;
}
button.problem {
  cursor: pointer;
}
button.problem:hover {
  background: var(--surface-2);
}
</style>
