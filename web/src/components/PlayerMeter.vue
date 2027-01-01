<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
const props = defineProps<{ /** null: not known */ players: number | null; max: number; dim?: boolean }>()
const { t } = useI18n()
const pct = computed(() =>
  props.max && props.players ? Math.min(100, Math.round((props.players / props.max) * 100)) : 0,
)
</script>

<template>
  <span v-if="players === null" class="num text-muted"
    ><span class="sr-only">{{ t('fleet.colPlayers') }}: </span>–</span
  >
  <span
    v-else
    class="inline-flex items-center gap-2"
    :class="dim ? 'text-muted' : ''"
    :aria-label="t('fleet.playersOf', { n: players, max })"
  >
    <span class="num min-w-[4.2ch] text-end font-bold rtl:text-start" dir="ltr"
      >{{ players }}<span class="font-normal text-muted">/{{ max }}</span></span
    >
    <span class="relative h-1.5 w-14 overflow-hidden rounded-full bg-surface-3" aria-hidden="true">
      <span
        class="absolute inset-y-0 start-0 rounded-full"
        :class="pct >= 90 ? 'bg-warn' : 'bg-accent'"
        :style="{ width: pct + '%' }"
      />
    </span>
  </span>
</template>
