<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { useI18n } from 'vue-i18n'
import { ArrowUpCircle, Clock } from 'lucide-vue-next'
import type { ServerSummary } from '../api'
defineProps<{ s: ServerSummary; hideVersion?: boolean; withAuth?: boolean }>()
const { t } = useI18n()
</script>

<template>
  <span v-if="s.build && !hideVersion" class="badge num" :title="bidiSafe(s.versionName)" dir="auto">{{
    bidiSafe(s.versionName || s.build)
  }}</span>
  <!-- compact: a waiting update says already that the server is outdated -->
  <span
    v-if="s.updateAvailable && !(hideVersion && s.pending?.kind === 'update')"
    class="badge badge-warn min-w-0"
    :title="t('badge.update')"
    ><ArrowUpCircle :size="14" class="flex-none" aria-hidden="true" /><span
      :class="hideVersion && s.pending ? 'sr-only' : 'truncate'"
      >{{ t('badge.update') }}</span
    ></span
  >
  <span v-if="s.pending" class="badge badge-info min-w-0" :title="t(`pending.${s.pending.kind}Long`)"
    ><Clock :size="14" class="flex-none" aria-hidden="true" /><span class="truncate">{{
      t(`pending.${s.pending.kind}`)
    }}</span></span
  >
  <span v-if="withAuth && s.state === 'auth_failed'" class="badge badge-danger">{{ t('state.auth_failed') }}</span>
</template>
