<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ArrowUpCircle, Clock } from 'lucide-vue-next'
import type { ServerSummary } from '../api'
defineProps<{ s: ServerSummary; hideVersion?: boolean; withAuth?: boolean }>()
const { t } = useI18n()
</script>

<template>
  <span v-if="s.build && !hideVersion" class="badge num" :title="s.versionName">{{ s.versionName || s.build }}</span>
  <span v-if="s.updateAvailable" class="badge badge-warn"><ArrowUpCircle :size="14" aria-hidden="true" />{{ t('badge.update') }}</span>
  <span v-if="s.pending" class="badge badge-info" :title="t(`pending.${s.pending.kind}Long`)"><Clock :size="14" aria-hidden="true" />{{ t(`pending.${s.pending.kind}`) }}</span>
  <span v-if="withAuth && s.state === 'auth_failed'" class="badge badge-danger">{{ t('state.auth_failed') }}</span>
</template>
