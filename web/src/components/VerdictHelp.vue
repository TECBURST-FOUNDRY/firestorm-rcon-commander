<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// What the four buttons of a decision mean, once per page: "Insult or threat" covers threats as well, so that a threat is
// not sorted under "Neither". It says nothing about scores or reasons.
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
</script>

<template>
  <details class="verdict-help" data-testid="verdict-help">
    <summary>{{ t('moderation.verdictHelpLabel') }}</summary>
    <p class="m-0 mt-1">{{ t('moderation.verdictHelp') }}</p>
  </details>
</template>
