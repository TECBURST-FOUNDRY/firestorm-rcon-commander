<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// First run: the setup code (shown in the commander's window, or in <data>/setup-code), a username and a password create the first Super admin.
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Loader2, UserCog } from 'lucide-vue-next'
import { api, isMock } from '../api'
import AuthCard from '../components/AuthCard.vue'
import { errorMessage } from '../i18n'
import { checkNewPassword, errorField } from '../lib/rules'
import { validUsername } from '../lib/rbacUi'
import { useAuth } from '../stores/auth'
import { heldSetupCode } from '../lib/setupCode'

const { t } = useI18n()
const router = useRouter()
const auth = useAuth()
const fromAddress = heldSetupCode() // the first-start window opens this page with the code in the address
const code = ref(fromAddress),
  username = ref('admin'),
  displayName = ref(''),
  password = ref(''),
  again = ref('')
const errors = ref<{ id: string; msg: string }[]>([])
const busy = ref(false)
const summary = ref<HTMLElement>()
const MOCK_CODE = 'MOCK1-MOCK2-MOCK3-MOCK4'

// without an open setup (a user exists) there is nothing to do here
onMounted(async () => {
  try {
    await api.setupStatus()
  } catch {
    await router.replace('/login')
  }
})

async function submit() {
  errors.value = []
  if (!code.value.trim()) errors.value.push({ id: 'su-code', msg: t('setup.errCode') })
  if (!validUsername(username.value.trim())) errors.value.push({ id: 'su-name', msg: t('setup.errUsername') })
  const len = checkNewPassword(password.value)
  if (len !== 'ok')
    errors.value.push({ id: 'su-pw', msg: len === 'short' ? t('password.errLength') : t('password.errLengthMax') })
  else if (password.value !== again.value) errors.value.push({ id: 'su-again', msg: t('password.errMatch') })
  if (errors.value.length) {
    await Promise.resolve()
    summary.value?.focus()
    return
  }
  busy.value = true
  try {
    await api.setup({
      code: code.value.trim(),
      username: username.value.trim(),
      displayName: displayName.value.trim() || undefined,
      password: password.value,
    })
    await auth.load()
    await router.replace('/')
  } catch (e) {
    const c = (e as { code?: string }).code
    errors.value = [
      {
        id:
          c === 'invalid_setup_code' || c === 'too_many_attempts'
            ? 'su-code'
            : errorField(e) === 'password'
              ? 'su-pw'
              : 'su-name',
        msg: errorField(e) === 'password' ? t('errors.field_next') : errorMessage(e),
      },
    ]
    if (c === 'not_found') await router.replace('/login')
    await Promise.resolve()
    summary.value?.focus()
  } finally {
    busy.value = false
  }
}
const err = (id: string) => errors.value.find((e) => e.id === id)?.msg
</script>

<template>
  <AuthCard :title="t('setup.title')" :subtitle="t('setup.intro')">
    <form class="flex flex-col gap-3" novalidate @submit.prevent="submit">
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
      <div>
        <label class="label" for="su-code">{{ t('setup.code') }}</label>
        <input
          id="su-code"
          v-model="code"
          class="input mono"
          type="text"
          autocomplete="off"
          autocapitalize="characters"
          spellcheck="false"
          :aria-invalid="!!err('su-code')"
          aria-describedby="su-code-h"
          :autofocus="!fromAddress"
        />
        <p id="su-code-h" class="hint">{{ fromAddress ? t('setup.codeFilled') : t('setup.codeHint') }}</p>
        <p v-if="isMock" class="hint">{{ t('setup.mockCode', { code: MOCK_CODE }) }}</p>
      </div>
      <div>
        <label class="label" for="su-name">{{ t('setup.username') }}</label><input
          id="su-name"
          v-model="username"
          class="input"
          type="text"
          autocomplete="username"
          autocapitalize="off"
          spellcheck="false"
          maxlength="32"
          :aria-invalid="!!err('su-name')"
        />
      </div>
      <div>
        <label class="label" for="su-display">{{ t('setup.displayName') }}</label><input
          id="su-display"
          v-model="displayName"
          class="input"
          type="text"
          autocomplete="name"
          maxlength="64"
          aria-describedby="su-display-h"
        />
        <p id="su-display-h" class="hint">{{ t('setup.displayHint') }}</p>
      </div>
      <div>
        <label class="label" for="su-pw">{{ t('password.new') }}</label><input
          id="su-pw"
          v-model="password"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('su-pw')"
          aria-describedby="su-pw-h"
        />
        <p id="su-pw-h" class="hint">{{ t('password.hint') }}</p>
      </div>
      <div>
        <label class="label" for="su-again">{{ t('password.repeat') }}</label><input
          id="su-again"
          v-model="again"
          class="input"
          type="password"
          autocomplete="new-password"
          :aria-invalid="!!err('su-again')"
        />
      </div>
      <button type="submit" class="btn btn-primary w-full" :disabled="busy" data-testid="setup-submit">
        <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" /><UserCog
          v-else
          :size="18"
          aria-hidden="true"
        />{{ t('setup.submit') }}
      </button>
    </form>
  </AuthCard>
</template>
