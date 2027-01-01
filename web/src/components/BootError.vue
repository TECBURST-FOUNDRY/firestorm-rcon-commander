<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The first question to the panel (who is signed in) got no answer: the page would stay blank. It says so, tries again
// by itself with growing pauses and has a button for it.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { RefreshCw, WifiOff } from 'lucide-vue-next'
import { ApiError } from '../api'
import { useAuth } from '../stores/auth'
import { retryDelay } from '../lib/backoff'

const { t } = useI18n()
const auth = useAuth()
const router = useRouter()
const busy = ref(false)
let attempt = 0
let timer: ReturnType<typeof setTimeout> | undefined
const unreachable = computed(() => {
  const e = auth.loadError
  return (
    !(e instanceof ApiError) ||
    e.status === 0 ||
    [502, 504].includes(e.status) ||
    (e.status === 503 && e.code !== 'internal')
  )
})

function later() {
  clearTimeout(timer)
  timer = setTimeout(() => void retry(), retryDelay(attempt++) * 1000)
}
async function retry() {
  if (busy.value) return
  busy.value = true
  clearTimeout(timer)
  try {
    await auth.load()
    // the first navigation was held back: go where the address says
    await router.replace(location.pathname + location.search + location.hash)
  } catch {
    later()
  } finally {
    busy.value = false
  }
}
onMounted(later)
onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <main
    class="mx-auto flex min-h-dvh max-w-md flex-col items-center justify-center gap-3 px-6 text-center"
    data-testid="boot-error"
  >
    <WifiOff :size="36" class="text-warn" aria-hidden="true" />
    <h1 class="m-0 text-xl font-extrabold">{{ t('boot.title') }}</h1>
    <p class="m-0" role="alert">{{ unreachable ? t('boot.unreachable') : t('boot.failed') }}</p>
    <p class="m-0 text-muted">{{ t('boot.auto') }}</p>
    <button type="button" class="btn btn-primary" :disabled="busy" data-testid="boot-retry" @click="retry">
      <RefreshCw :size="18" :class="busy ? 'animate-spin' : ''" aria-hidden="true" />{{ t('common.retry') }}
    </button>
  </main>
</template>
