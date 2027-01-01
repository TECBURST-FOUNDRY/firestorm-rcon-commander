<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { UserStatus } from '../api'

defineProps<{ status: UserStatus }>()
const { t } = useI18n()
const cls: Record<UserStatus, string> = {
  active: 'badge-ok',
  disabled: 'badge-danger',
  invited: 'badge-info',
  waiting: 'badge-warn',
}
</script>

<template>
  <span class="badge" :class="cls[status]" data-testid="user-status">{{ t(`users.status_${status}`) }}</span>
</template>
