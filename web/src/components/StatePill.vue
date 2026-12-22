<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { ServerState } from '../api'
defineProps<{ state: ServerState; compact?: boolean }>()
const { t } = useI18n()
</script>

<template>
  <span class="inline-flex items-center gap-2 whitespace-nowrap font-semibold">
    <span class="dot" :class="`dot-${state}`" aria-hidden="true" />
    <span :class="compact ? 'sr-only' : ''">{{ t(`state.${state}`) }}</span>
  </span>
</template>
