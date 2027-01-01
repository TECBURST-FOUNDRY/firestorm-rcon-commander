<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Below 360 px the panel is not supported: App.vue hides it by CSS (nothing typed is lost) and this shows instead. It is
// a modal dialog of its own, because a dialog that was open keeps the rest of the page inert, hidden or not.
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Smartphone } from 'lucide-vue-next'
import { useMeta } from '../stores/meta'
import { useMedia } from '../lib/useMedia'

const { t } = useI18n()
const meta = useMeta()
const el = ref<HTMLDialogElement>()
const narrow = useMedia('not all and (min-width: 360px)') // the same limit as max-[360px] in App.vue
const width = ref(innerWidth)
const measure = () => {
  width.value = innerWidth
}
/** The source of this deployment; on GitHub its issues. */
const link = computed(() =>
  meta.sourceUrl.startsWith('https://github.com/') ? `${meta.sourceUrl.replace(/\/$/, '')}/issues` : meta.sourceUrl,
)
function sync() {
  if (narrow.value && !el.value?.open) el.value?.showModal()
  else if (!narrow.value) el.value?.close()
}
watch(narrow, sync, { flush: 'post' })
onMounted(() => {
  addEventListener('resize', measure)
  void meta.load()
  sync()
})
onBeforeUnmount(() => removeEventListener('resize', measure))
</script>

<template>
  <dialog
    ref="el"
    class="m-0 h-dvh max-h-none w-screen max-w-none flex-col items-center justify-center gap-3 border-0 bg-bg px-5 py-6 text-center text-text open:flex"
    aria-labelledby="narrow-title"
    data-testid="narrow-notice"
    @cancel.prevent
    @close="sync"
  >
    <Smartphone :size="36" class="flex-none text-warn" aria-hidden="true" />
    <h1 id="narrow-title" tabindex="-1" autofocus class="m-0 outline-none text-xl font-extrabold">
      {{ t('narrow.title') }}
    </h1>
    <p class="m-0">{{ t('narrow.text', { min: 360, n: width }) }}</p>
    <p class="m-0 text-muted">{{ t('narrow.tip') }}</p>
    <p v-if="link" class="m-0 mt-3 w-full border-t border-border pt-4 text-muted">
      {{ t('narrow.issue') }}
      <a
        :href="link"
        target="_blank"
        rel="noopener noreferrer"
        class="mt-1 flex min-h-[var(--tap)] items-center justify-center text-sm font-semibold text-accent-text underline [overflow-wrap:anywhere]"
        data-testid="narrow-issue"
        >{{ link.replace('https://', '') }}</a
      >
    </p>
  </dialog>
</template>
