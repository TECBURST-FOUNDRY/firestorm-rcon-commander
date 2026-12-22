<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The whole logo, scaled with its aspect ratio kept (2000x777). Size it with a height or width class on the caller.
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
</script>

<template>
  <img src="/brand/logo-800.png" :alt="t('app.name')" width="800" height="311" class="block flex-none object-contain" />
</template>
