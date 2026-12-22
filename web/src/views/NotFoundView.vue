<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
</script>
<template>
  <section class="py-16 text-center">
    <h1 class="text-xl sm:text-2xl font-extrabold">{{ t('notFound.title') }}</h1>
    <p class="text-muted">{{ t('notFound.body') }}</p>
    <RouterLink to="/" class="btn btn-primary mt-4 no-underline">{{ t('notFound.back') }}</RouterLink>
  </section>
</template>
