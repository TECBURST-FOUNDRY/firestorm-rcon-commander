<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The re-login dialog of the admin pages (lib/adminReauth.ts), mounted once. It learns which second factors the
// account has when it opens for one.
import { onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import ReauthDialog from './ReauthDialog.vue'
import { api } from '../api'
import { adminReauth } from '../lib/adminReauth'
import { reauthResult } from '../lib/useReauth'
import { useToasts } from '../stores/toast'

const { t } = useI18n()
const router = useRouter()
const toasts = useToasts()
// a provider login again leaves the page and comes back to it; the account pages read the result themselves
const ownResult = ['/account/security', '/tokens', '/password']
onMounted(async () => {
  await router.isReady()
  if (ownResult.includes(router.currentRoute.value.path)) return
  const back = reauthResult()
  if (back === 'ok') toasts.ok(t('reauth.providerDone'))
  else if (back === 'error') toasts.error(t('reauth.providerFailed'))
})

const hasTotp = ref(false)
const hasPasskey = ref(false)
watch(
  () => adminReauth.state.open,
  async (open) => {
    if (!open || adminReauth.state.method !== 'second') return
    try {
      const s = await api.security()
      hasTotp.value = s.totp
      hasPasskey.value = s.passkeys.length > 0
    } catch {
      /* the dialog still takes a recovery code */
    }
  },
)
</script>

<template>
  <ReauthDialog
    :open="adminReauth.state.open"
    :method="adminReauth.state.method"
    :provider="adminReauth.state.provider"
    :has-totp="hasTotp"
    :has-passkey="hasPasskey"
    @done="adminReauth.done"
  />
</template>
