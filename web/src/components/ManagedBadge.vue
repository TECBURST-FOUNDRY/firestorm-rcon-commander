<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { Lock } from 'lucide-vue-next'

/**
 * "Managed by config file": an object the configuration file owns. The explanation is real text for screen
 * readers; give the controls it locks `aria-describedby` = this `id`, so a disabled control keeps its reason.
 */
defineProps<{ id: string; /** a list row: the lock alone, its text for screen readers */ compact?: boolean }>()
const { t } = useI18n()
</script>

<template>
  <span class="inline-flex flex-wrap items-center gap-x-2">
    <Lock
      v-if="compact"
      :size="15"
      class="flex-none text-info"
      role="img"
      :aria-label="t('managed.badge')"
      data-testid="managed-badge"
    />
    <span v-else class="badge badge-info whitespace-normal" data-testid="managed-badge"
      ><Lock :size="14" class="flex-none" aria-hidden="true" />{{ t('managed.badge') }}</span
    >
    <span :id="id" class="sr-only">{{ t('managed.reason') }}</span>
  </span>
</template>
