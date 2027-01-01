<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// What a player search left out: visits beyond the ones fetched, and other names of computers beyond the ones looked up.
import { useI18n } from 'vue-i18n'
import { API_MAX_LIMIT } from '../lib/paging'

defineProps<{
  /** Visits fetched, and visits the search matches. */
  shown: number
  total: number
  /** Computers with several names among the matches; the API answers with the names of the first API_MAX_LIMIT. */
  computers: number
}>()
const { t } = useI18n()
</script>

<template>
  <p v-if="shown < total" class="mb-2 mt-0 text-muted" role="status">{{ t('find.truncated', { shown, total }) }}</p>
  <p v-if="computers > API_MAX_LIMIT" class="mb-2 mt-0 text-muted" role="status">
    {{ t('find.namesMissing', { shown: API_MAX_LIMIT, total: computers }) }}
  </p>
</template>
