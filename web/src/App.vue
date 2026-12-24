<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { watch } from 'vue'
import { RouterView, useRouter, useRoute } from 'vue-router'
import ConfirmHost from './components/ConfirmHost.vue'
import ReauthHost from './components/ReauthHost.vue'
import Toasts from './components/Toasts.vue'
import BootError from './components/BootError.vue'
import NarrowNotice from './components/NarrowNotice.vue'
import { useAuth } from './stores/auth'

const auth = useAuth()
const router = useRouter()
const route = useRoute()
// a 401 anywhere (REST or stream) sends the user back to the login page
watch(() => auth.me, (me) => {
  if (!me && auth.checked && route.path !== '/login') void router.replace({ path: '/login', query: { next: route.fullPath } })
})
</script>

<template>
  <div class="contents max-[360px]:hidden">
    <RouterView />
    <BootError v-if="auth.loadFailed" />
    <ConfirmHost />
    <ReauthHost />
    <Toasts />
  </div>
  <NarrowNotice class="hidden max-[360px]:flex" />
</template>
