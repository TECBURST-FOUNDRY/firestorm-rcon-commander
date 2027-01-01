<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The fresh check before a sensitive change: the password for an account without a second factor, otherwise a code
// from the authenticator app, a recovery code or a passkey.
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Fingerprint, Loader2 } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import { api, isMock } from '../api'
import { errorMessage } from '../i18n'
import { getPasskey, webauthnSupported } from '../lib/webauthn'

const props = defineProps<{
  open: boolean
  method: 'password' | 'second' | 'provider'
  provider?: string
  hasTotp: boolean
  hasPasskey: boolean
}>()
const emit = defineEmits<{ done: [boolean] }>()
const { t } = useI18n()
const kind = ref<'totp' | 'recovery'>('totp')
const value = ref('')
const error = ref('')
const busy = ref(false)
watch(
  () => props.open,
  (o) => {
    if (o) {
      value.value = ''
      error.value = ''
      kind.value = props.hasTotp ? 'totp' : 'recovery'
    }
  },
)
// the factors may be learned after the dialog opened
watch(
  () => props.hasTotp,
  (h) => {
    if (props.open) kind.value = h ? 'totp' : 'recovery'
  },
)

async function submit() {
  if (!value.value.trim()) {
    error.value = t('reauth.required')
    return
  }
  busy.value = true
  error.value = ''
  try {
    await api.reauth(props.method === 'password' ? 'password' : kind.value, value.value.trim())
    emit('done', true)
  } catch (e) {
    error.value = errorMessage(e)
    value.value = ''
  } finally {
    busy.value = false
  }
}
// the provider login again: the page is left, and the server sends the browser back to this page (?reauth=ok|error)
async function providerAgain() {
  busy.value = true
  error.value = ''
  try {
    if (isMock) {
      await api.mockProviderReauth()
      emit('done', true)
      return
    }
    location.assign(api.providerReauthUrl(props.provider ?? '', location.pathname))
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
async function passkey() {
  busy.value = true
  error.value = ''
  try {
    const opts = await api.reauthPasskeyBegin()
    await api.reauthPasskeyFinish(await getPasskey(opts))
    emit('done', true)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Dialog
    :model-value="open"
    :title="t('reauth.title')"
    @update:model-value="
      (v) => {
        if (!v) emit('done', false)
      }
    "
  >
    <div v-if="method === 'provider'" class="flex flex-col gap-3">
      <p class="m-0 text-muted">{{ t('reauth.introProvider') }}</p>
      <p v-if="error" class="field-error !mt-0" role="alert">{{ error }}</p>
      <button
        type="button"
        class="btn btn-primary self-start"
        :disabled="busy"
        data-testid="reauth-provider"
        @click="providerAgain"
      >
        <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" />{{ t('reauth.providerAgain') }}
      </button>
    </div>
    <form v-else class="flex flex-col gap-3" novalidate @submit.prevent="submit">
      <p class="m-0 text-muted">{{ method === 'password' ? t('reauth.introPassword') : t('reauth.introSecond') }}</p>
      <div v-if="method === 'password'">
        <label class="label" for="reauth-pw">{{ t('login.password') }}</label>
        <input
          id="reauth-pw"
          v-model="value"
          class="input"
          type="password"
          autocomplete="current-password"
          data-testid="reauth-input"
          :aria-invalid="!!error"
          :aria-describedby="error ? 'reauth-err' : undefined"
        />
      </div>
      <template v-else>
        <div v-if="hasTotp" class="flex gap-2" role="group" :aria-label="t('reauth.kind')">
          <button
            type="button"
            class="btn flex-1"
            :aria-pressed="kind === 'totp'"
            :class="kind === 'totp' ? 'btn-primary' : ''"
            @click="kind = 'totp'"
          >
            {{ t('twofactor.codeApp') }}
          </button>
          <button
            type="button"
            class="btn flex-1"
            :aria-pressed="kind === 'recovery'"
            :class="kind === 'recovery' ? 'btn-primary' : ''"
            @click="kind = 'recovery'"
          >
            {{ t('twofactor.codeRecovery') }}
          </button>
        </div>
        <div>
          <label class="label" for="reauth-code">{{
            kind === 'totp' ? t('twofactor.code') : t('twofactor.recoveryCode')
          }}</label>
          <input
            id="reauth-code"
            v-model="value"
            class="input mono"
            type="text"
            :inputmode="kind === 'totp' ? 'numeric' : 'text'"
            autocomplete="one-time-code"
            autocapitalize="off"
            spellcheck="false"
            data-testid="reauth-input"
            :aria-invalid="!!error"
            :aria-describedby="error ? 'reauth-err' : undefined"
          />
        </div>
      </template>
      <p v-if="error" id="reauth-err" class="field-error !mt-0" role="alert">{{ error }}</p>
      <div class="flex flex-wrap gap-2">
        <button type="submit" class="btn btn-primary" :disabled="busy" data-testid="reauth-submit">
          <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" />{{ t('reauth.submit') }}
        </button>
        <button
          v-if="method === 'second' && hasPasskey && webauthnSupported()"
          type="button"
          class="btn"
          :disabled="busy"
          data-testid="reauth-passkey"
          @click="passkey"
        >
          <Fingerprint :size="18" aria-hidden="true" />{{ t('twofactor.usePasskey') }}
        </button>
      </div>
    </form>
  </Dialog>
</template>
