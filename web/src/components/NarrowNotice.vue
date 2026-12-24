<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Below 360 px the panel is not supported: App.vue hides it by CSS (nothing typed is lost) and shows this instead.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Smartphone } from 'lucide-vue-next'
import { useMeta } from '../stores/meta'

const { t } = useI18n()
const meta = useMeta()
const width = ref(innerWidth)
const measure = () => { width.value = innerWidth }
/** The source of this deployment; on GitHub its issues. */
const link = computed(() => meta.sourceUrl.startsWith('https://github.com/') ? `${meta.sourceUrl.replace(/\/$/, '')}/issues` : meta.sourceUrl)
onMounted(() => { addEventListener('resize', measure); void meta.load() })
onBeforeUnmount(() => removeEventListener('resize', measure))
</script>

<template>
  <main class="mx-auto min-h-dvh max-w-md flex-col items-center justify-center gap-3 px-5 py-6 text-center" data-testid="narrow-notice">
    <Smartphone :size="36" class="flex-none text-warn" aria-hidden="true" />
    <h1 class="m-0 text-xl font-extrabold">{{ t('narrow.title') }}</h1>
    <p class="m-0">{{ t('narrow.text', { min: 360, n: width }) }}</p>
    <p class="m-0 text-muted">{{ t('narrow.tip') }}</p>
    <p v-if="link" class="m-0 mt-3 w-full border-t border-border pt-4 text-muted">{{ t('narrow.issue') }}
      <a :href="link" target="_blank" rel="noopener noreferrer" class="flex min-h-[var(--tap)] items-center justify-center text-sm font-semibold text-accent-text underline [overflow-wrap:anywhere]" data-testid="narrow-issue">{{ link.replace('https://', '') }}</a>
    </p>
  </main>
</template>
