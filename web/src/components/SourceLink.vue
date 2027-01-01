<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// "Source code": the AGPL asks a modified deployment to offer its users the source. The URL is the -source-url setting.
import { onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { Code } from 'lucide-vue-next'
import { useMeta } from '../stores/meta'

const { t } = useI18n()
const meta = useMeta()
onMounted(() => {
  void meta.load()
})
</script>

<template>
  <a
    v-if="meta.sourceUrl"
    :href="meta.sourceUrl"
    target="_blank"
    rel="noopener noreferrer"
    class="inline-flex min-h-[var(--tap)] items-center gap-2 text-muted underline"
    data-testid="source-link"
  >
    <Code :size="16" aria-hidden="true" />{{ t('source.link') }}<span class="sr-only"> ({{ t('source.newTab') }})</span>
  </a>
</template>
