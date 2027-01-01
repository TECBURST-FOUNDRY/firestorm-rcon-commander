<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The invite link opens here: /invite#<token>. The invitee chooses a password and is logged in.
import { bidiSafe } from '../i18n/bidi'
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { KeyRound, Loader2 } from 'lucide-vue-next'
import { api, type InviteInfo } from '../api'
import AuthCard from '../components/AuthCard.vue'
import { errorMessage } from '../i18n'
import { tokenFromHash } from '../lib/rbacUi'
import { checkNewPassword, errorField } from '../lib/rules'
import { useAuth } from '../stores/auth'

const { t } = useI18n()
const router = useRouter()
const auth = useAuth()
const token = ref('')
const info = ref<InviteInfo | null>(null)
const state = ref<'loading' | 'ready' | 'invalid'>('loading')
const password = ref(''),
  again = ref('')
const errors = ref<{ id: string; msg: string }[]>([])
const busy = ref(false)
const summary = ref<HTMLElement>()

onMounted(async () => {
  token.value = tokenFromHash(location.hash)
  // the token leaves the address bar and the history entry at once
  if (location.hash) history.replaceState(history.state, '', location.pathname + location.search)
  if (!token.value) {
    state.value = 'invalid'
    return
  }
  try {
    info.value = await api.inviteLookup(token.value)
    state.value = 'ready'
  } catch {
    state.value = 'invalid'
  }
})

async function submit() {
  errors.value = []
  const len = checkNewPassword(password.value)
  if (len !== 'ok')
    errors.value.push({ id: 'iv-pw', msg: len === 'short' ? t('password.errLength') : t('password.errLengthMax') })
  else if (password.value !== again.value) errors.value.push({ id: 'iv-again', msg: t('password.errMatch') })
  if (errors.value.length) {
    await Promise.resolve()
    summary.value?.focus()
    return
  }
  busy.value = true
  try {
    await api.inviteAccept(token.value, password.value)
    await auth.load()
    await router.replace('/')
  } catch (e) {
    if ((e as { code?: string }).code === 'invite_invalid') {
      state.value = 'invalid'
      return
    }
    errors.value = [{ id: 'iv-pw', msg: errorField(e) === 'password' ? t('errors.field_next') : errorMessage(e) }]
    await Promise.resolve()
    summary.value?.focus()
  } finally {
    busy.value = false
  }
}
const err = (id: string) => errors.value.find((e) => e.id === id)?.msg
</script>

<template>
  <AuthCard
    :title="state === 'invalid' ? t('invite.invalidTitle') : t('invite.acceptTitle')"
    :subtitle="state === 'ready' && info ? t('invite.acceptIntro', { name: info.displayName }) : undefined"
  >
    <div v-if="state === 'loading'" class="skeleton h-24" aria-busy="true" />
    <div v-else-if="state === 'invalid'" role="alert" data-testid="invite-invalid">
      <p class="mt-0">{{ t('invite.invalidBody') }}</p>
      <RouterLink to="/login" class="btn no-underline">{{ t('invite.toLogin') }}</RouterLink>
    </div>
    <form v-else class="flex flex-col gap-3" novalidate @submit.prevent="submit">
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
      <p class="m-0">
        {{ t('invite.yourUsername') }}
        <strong class="mono" data-testid="invite-username">{{ bidiSafe(info?.username) }}</strong>
      </p>
      <input
        type="text"
        name="username"
        :value="info?.username"
        autocomplete="username"
        class="sr-only"
        tabindex="-1"
        aria-hidden="true"
        readonly
      />
      <div>
        <label class="label" for="iv-pw">{{ t('password.new') }}</label><input
          id="iv-pw"
          v-model="password"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('iv-pw')"
          aria-describedby="iv-pw-h"
          autofocus
        />
        <p id="iv-pw-h" class="hint">{{ t('password.hint') }}</p>
      </div>
      <div>
        <label class="label" for="iv-again">{{ t('password.repeat') }}</label><input
          id="iv-again"
          v-model="again"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('iv-again')"
        />
      </div>
      <button type="submit" class="btn btn-primary w-full" :disabled="busy" data-testid="invite-submit">
        <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" /><KeyRound
          v-else
          :size="18"
          aria-hidden="true"
        />{{ t('invite.accept') }}
      </button>
    </form>
  </AuthCard>
</template>
