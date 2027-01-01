<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { LogOut } from 'lucide-vue-next'
import BrandLogo from '../components/BrandLogo.vue'
import { useAuth } from '../stores/auth'

const { t } = useI18n()
const auth = useAuth()
const router = useRouter()
async function out() {
  if (await auth.logout()) await router.replace('/login')
}
</script>

<template>
  <main class="grid min-h-dvh place-items-center px-4 py-10">
    <div class="card flex w-full max-w-md flex-col gap-4 p-6 text-center shadow-[var(--shadow)]">
      <h1 class="m-0"><BrandLogo class="mx-auto h-auto w-full max-w-[16rem]" /></h1>
      <h2 class="m-0 text-xl font-extrabold" data-testid="no-access-title">{{ t('noAccess.title') }}</h2>
      <p class="m-0 text-muted">{{ t('noAccess.body', { name: auth.me?.displayName || auth.username }) }}</p>
      <button type="button" class="btn mx-auto" @click="out">
        <LogOut :size="18" aria-hidden="true" />{{ t('noAccess.logout') }}
      </button>
    </div>
  </main>
</template>
