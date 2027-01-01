<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import PageHeader from '../components/PageHeader.vue'
import { api } from '../api'
import ReauthDialog from '../components/ReauthDialog.vue'
import { reauthResult, useReauth } from '../lib/useReauth'
import { errorMessage } from '../i18n'
import { checkNewPassword, errorField } from '../lib/rules'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'

const { t } = useI18n()
const auth = useAuth()
const toasts = useToasts()
const router = useRouter()
const current = ref(''),
  next = ref(''),
  again = ref('')
const errors = ref<{ id: string; msg: string }[]>([])
const busy = ref(false)
const summary = ref<HTMLElement>()
// an account with a second factor also needs a fresh check (428): the dialog asks, then the call repeats
const reauth = useReauth()
const hasTotp = ref(false),
  hasPasskey = ref(false)
onMounted(async () => {
  if (reauthResult() === 'ok') toasts.ok(t('reauth.providerDone'))
  try {
    const s = await api.security()
    hasTotp.value = s.totp
    hasPasskey.value = s.passkeys.length > 0
  } catch {
    /* provider account */
  }
})

async function submit() {
  errors.value = []
  if (!current.value) errors.value.push({ id: 'pw-current', msg: t('password.errCurrent') })
  const len = checkNewPassword(next.value)
  if (len === 'short') errors.value.push({ id: 'pw-next', msg: t('password.errLength') })
  else if (len === 'long') errors.value.push({ id: 'pw-next', msg: t('password.errLengthMax') })
  else if (next.value !== again.value) errors.value.push({ id: 'pw-again', msg: t('password.errMatch') })
  if (errors.value.length) {
    await Promise.resolve()
    summary.value?.focus()
    return
  }
  busy.value = true
  try {
    let changed = false
    let ended = 0
    await reauth.guarded(async () => {
      // the answer carries how many API tokens ended with the old password (204 when none did)
      ended = (await api.changePassword(current.value, next.value))?.revokedTokens ?? 0
      changed = true
    })
    if (!changed) return // the check was cancelled
    await auth.load()
    toasts.ok(ended > 0 ? t('password.doneTokens', { n: ended }, ended) : t('password.done'))
    await router.replace('/')
  } catch (e) {
    errors.value = [{ id: errorField(e) === 'next' ? 'pw-next' : 'pw-current', msg: errorMessage(e) }]
    await Promise.resolve()
    summary.value?.focus()
  } finally {
    busy.value = false
  }
}
const err = (id: string) => errors.value.find((e) => e.id === id)?.msg
</script>

<template>
  <section class="mx-auto max-w-lg">
    <PageHeader :title="t('password.title')" :intro="t('password.intro')" />
    <form class="card flex flex-col gap-4 p-5" novalidate @submit.prevent="submit">
      <div
        v-if="errors.length"
        ref="summary"
        tabindex="-1"
        role="alert"
        class="rounded-xl border border-danger-text p-3"
      >
        <p class="m-0 font-bold text-danger-text">{{ t('common.fixErrors') }}</p>
        <ul class="m-0 mt-1 list-disc ps-5">
          <li v-for="e in errors" :key="e.id">
            <a :href="`#${e.id}`">{{ e.msg }}</a>
          </li>
        </ul>
      </div>
      <input
        type="text"
        name="username"
        :value="auth.username"
        autocomplete="username"
        class="sr-only"
        tabindex="-1"
        aria-hidden="true"
        readonly
      />
      <div>
        <label class="label" for="pw-current">{{ t('password.current') }}</label><input
          id="pw-current"
          v-model="current"
          class="input"
          type="password"
          autocomplete="current-password"
          :aria-invalid="!!err('pw-current')"
        />
        <p v-if="err('pw-current')" class="field-error">{{ err('pw-current') }}</p>
      </div>
      <div>
        <label class="label" for="pw-next">{{ t('password.new') }}</label><input
          id="pw-next"
          v-model="next"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('pw-next')"
        />
        <p class="hint">{{ t('password.hint') }}</p>
        <p v-if="err('pw-next')" class="field-error">{{ err('pw-next') }}</p>
      </div>
      <div>
        <label class="label" for="pw-again">{{ t('password.repeat') }}</label><input
          id="pw-again"
          v-model="again"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('pw-again')"
        />
        <p v-if="err('pw-again')" class="field-error">{{ err('pw-again') }}</p>
      </div>
      <p class="hint">{{ t('password.tokensNote') }}</p>
      <button type="submit" class="btn btn-primary self-start" :disabled="busy">{{ t('password.submit') }}</button>
    </form>
    <ReauthDialog
      :open="reauth.state.open"
      :method="reauth.state.method"
      :provider="reauth.state.provider"
      :has-totp="hasTotp"
      :has-passkey="hasPasskey"
      @done="reauth.done"
    />
  </section>
</template>
