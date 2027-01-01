<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Fingerprint, KeyRound, Loader2, LogIn, ShieldCheck } from 'lucide-vue-next'
import { safeNext } from '../lib/safeNext'
import BrandLogo from '../components/BrandLogo.vue'
import SourceLink from '../components/SourceLink.vue'
import { api, isMock, type LoginProviders } from '../api'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'
import { errorMessage } from '../i18n'
import { webauthnSupported } from '../lib/webauthn'
import LanguageMenu from '../components/LanguageMenu.vue'
import HelpTip from '../components/HelpTip.vue'

const { t, te } = useI18n()
const auth = useAuth()
const toasts = useToasts()
const router = useRouter()
const route = useRoute()
const username = ref('')
const password = ref('')
const busy = ref(false)
const error = ref(
  route.query.error
    ? te(`login.err_${String(route.query.error)}`)
      ? t(`login.err_${String(route.query.error)}`)
      : t('login.err_provider')
    : '',
)
const providers = ref<LoginProviders>({ local: true, providers: [] })
const mockIdentity = ref('new')
// the second step: the password was right and a second factor is enrolled (the ticket is a cookie, 5 minutes)
const second = ref<string[] | null>(null)
const kind = ref<'totp' | 'recovery'>('totp')
const code = ref('')
const recoveryLeft = ref<number | undefined>()

// a fresh install has no account yet: the setup page creates the first one (the route answers 404 once a user exists)
onMounted(async () => {
  try {
    await api.setupStatus()
    await router.replace('/setup')
    return
  } catch {
    /* nothing to set up */
  }
  try {
    providers.value = await api.loginProviders()
  } catch {
    /* the password form stays */
  }
})

// a provider login is a plain link in the real app; mock mode has no provider, so it signs in a simulated identity
async function mockLogin(id: string) {
  await api.mockProviderLogin(id, mockIdentity.value)
  await auth.load()
  await router.replace(auth.me?.waiting ? '/no-access' : '/')
}

async function enter() {
  await router.replace(auth.me?.stage === 'enrol' ? '/account/security' : safeNext(route.query.next))
}

async function submit() {
  if (!username.value.trim()) {
    error.value = t('login.usernameRequired')
    return
  }
  if (!password.value) {
    error.value = t('login.required')
    return
  }
  busy.value = true
  error.value = ''
  try {
    const out = await auth.login(username.value.trim(), password.value)
    if (out.twoFactor) {
      second.value = out.twoFactor.methods
      kind.value = out.twoFactor.methods.includes('totp') ? 'totp' : 'recovery'
      code.value = ''
      password.value = ''
      return
    }
    await enter()
  } catch (e) {
    error.value = errorMessage(e)
    password.value = ''
  } finally {
    busy.value = false
  }
}

async function submitSecond(method: 'totp' | 'recovery' | 'passkey') {
  if (method !== 'passkey' && !code.value.trim()) {
    error.value = t('login.required')
    return
  }
  busy.value = true
  error.value = ''
  try {
    recoveryLeft.value = await auth.secondStep(method, code.value.trim())
    if (recoveryLeft.value !== undefined && recoveryLeft.value <= 3)
      toasts.info(t('login.recoveryLeft', { n: recoveryLeft.value }, recoveryLeft.value))
    await enter()
  } catch (e) {
    const name = (e as DOMException)?.name
    if (name === 'NotAllowedError' || name === 'AbortError') error.value = t('passkey.cancelled')
    else {
      error.value = errorMessage(e)
      // a ticket that ended (5 minutes, five wrong codes) means starting again at the password
      if ((e as { code?: string }).code === 'two_factor_expired') second.value = null
    }
    code.value = ''
  } finally {
    busy.value = false
  }
}
async function passkeyOnly() {
  busy.value = true
  error.value = ''
  try {
    await auth.passkeyLogin()
    await enter()
  } catch (e) {
    const name = (e as DOMException)?.name
    error.value = name === 'NotAllowedError' || name === 'AbortError' ? t('passkey.cancelled') : errorMessage(e)
  } finally {
    busy.value = false
  }
}
function startOver() {
  second.value = null
  error.value = ''
  code.value = ''
}
</script>

<template>
  <main class="relative grid min-h-dvh place-items-center overflow-hidden px-4 py-10">
    <div
      class="pointer-events-none absolute inset-0 -z-10 opacity-70"
      style="
        background: radial-gradient(
          60rem 30rem at 50% -10%,
          color-mix(in srgb, var(--accent) 22%, transparent),
          transparent 70%
        );
      "
      aria-hidden="true"
    />
    <div class="absolute end-3 top-3">
      <LanguageMenu id="lang-l" align="end" />
    </div>
    <div class="flex w-full max-w-md flex-col items-center gap-6">
      <div class="w-full text-center">
        <h1 class="m-0"><BrandLogo class="mx-auto h-auto w-full max-w-[min(26rem,100%)]" /></h1>
        <p class="m-0 mt-2 text-muted">{{ t('login.subtitle') }}</p>
      </div>
      <div class="card w-full max-w-sm p-6 shadow-[var(--shadow)]">
        <form v-if="second" novalidate data-testid="second-step" @submit.prevent="submitSecond(kind)">
          <h2 class="m-0 mb-1 text-lg font-bold">
            <ShieldCheck :size="20" class="me-1 inline" aria-hidden="true" />{{ t('login.secondTitle') }}
          </h2>
          <p class="m-0 mb-3 text-muted">{{ kind === 'totp' ? t('login.secondTotp') : t('login.secondRecovery') }}</p>
          <label class="label" for="code">{{
            kind === 'totp' ? t('twofactor.code') : t('twofactor.recoveryCode')
          }}</label>
          <input
            id="code"
            v-model="code"
            class="input mono"
            type="text"
            name="code"
            :inputmode="kind === 'totp' ? 'numeric' : 'text'"
            autocomplete="one-time-code"
            autocapitalize="off"
            spellcheck="false"
            enterkeyhint="go"
            autofocus
            :aria-invalid="!!error"
            :aria-describedby="error ? 'pw-err' : undefined"
            data-testid="second-code"
          />
          <p v-if="error" id="pw-err" class="field-error" role="alert">{{ error }}</p>
          <button type="submit" class="btn btn-primary mt-5 w-full" :disabled="busy" data-testid="second-submit">
            <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" /><LogIn
              v-else
              :size="18"
              aria-hidden="true"
            />{{ t('login.secondSubmit') }}
          </button>
          <div class="mt-3 flex flex-col gap-2">
            <button
              v-if="second.includes('passkey') && webauthnSupported()"
              type="button"
              class="btn w-full"
              :disabled="busy"
              data-testid="second-passkey"
              @click="submitSecond('passkey')"
            >
              <Fingerprint :size="18" aria-hidden="true" />{{ t('twofactor.usePasskey') }}
            </button>
            <button
              v-if="kind === 'totp' && second.includes('totp')"
              type="button"
              class="btn btn-ghost w-full"
              data-testid="second-use-recovery"
              @click="
                () => {
                  kind = 'recovery'
                  code = ''
                  error = ''
                }
              "
            >
              {{ t('login.useRecovery') }}
            </button>
            <button
              v-else-if="second.includes('totp')"
              type="button"
              class="btn btn-ghost w-full"
              @click="
                () => {
                  kind = 'totp'
                  code = ''
                  error = ''
                }
              "
            >
              {{ t('login.useApp') }}
            </button>
            <button type="button" class="btn btn-ghost w-full" @click="startOver">{{ t('login.startOver') }}</button>
          </div>
          <p v-if="isMock" class="hint">{{ t('login.mockCode') }}</p>
        </form>
        <form v-else-if="providers.local" novalidate @submit.prevent="submit">
          <label class="label" for="un">{{ t('login.username') }}</label>
          <input
            id="un"
            v-model="username"
            class="input"
            type="text"
            name="username"
            autocomplete="username"
            autocapitalize="off"
            spellcheck="false"
            enterkeyhint="next"
            autofocus
            :aria-invalid="!!error"
            :aria-describedby="error ? 'pw-err' : undefined"
          />
          <label class="label mt-3" for="pw">{{ t('login.password') }}</label>
          <input
            id="pw"
            v-model="password"
            class="input"
            type="password"
            name="password"
            autocomplete="current-password"
            enterkeyhint="go"
            :aria-invalid="!!error"
            :aria-describedby="error ? 'pw-err' : undefined"
          />
          <p v-if="error" id="pw-err" class="field-error" role="alert">{{ error }}</p>
          <button type="submit" class="btn btn-primary mt-5 w-full" :disabled="busy">
            <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" /><LogIn
              v-else
              :size="18"
              aria-hidden="true"
            />{{ t('login.submit') }}
          </button>
        </form>
        <p v-else-if="!second" class="m-0 mb-3 text-muted" data-testid="local-off">{{ t('login.localOff') }}</p>
        <button
          v-if="!second && providers.passkeys && webauthnSupported()"
          type="button"
          class="btn mt-3 w-full"
          :disabled="busy"
          data-testid="passkey-signin"
          @click="passkeyOnly"
        >
          <Fingerprint :size="18" aria-hidden="true" />{{ t('login.withPasskey') }}
        </button>
        <div
          v-if="!second"
          class="mt-3 flex flex-wrap items-center justify-center gap-x-1 text-muted"
          data-testid="login-help"
        >
          <span>{{ t('login.helpLabel') }}</span><HelpTip :label="t('login.helpLabel')" :text="t('login.help')" />
        </div>
        <p v-if="!providers.local && !second && error" class="field-error" role="alert">{{ error }}</p>
        <div
          v-if="providers.providers.length && !second"
          class="flex flex-col gap-2"
          :class="providers.local ? 'mt-5 border-t border-border pt-5' : ''"
          data-testid="provider-buttons"
        >
          <p v-if="providers.local" class="m-0 text-center text-muted">{{ t('login.or') }}</p>
          <template v-for="p in providers.providers" :key="p.id">
            <button
              v-if="isMock"
              type="button"
              class="btn w-full"
              :data-testid="`provider-${p.id}`"
              @click="mockLogin(p.id)"
            >
              <KeyRound :size="18" aria-hidden="true" />{{ t('login.with', { name: p.name }) }}
            </button>
            <a
              v-else
              class="btn w-full no-underline"
              :href="`/api/auth/start?provider=${encodeURIComponent(p.id)}`"
              :data-testid="`provider-${p.id}`"
              ><KeyRound :size="18" aria-hidden="true" />{{ t('login.with', { name: p.name }) }}</a
            >
          </template>
          <div v-if="isMock" class="mt-1">
            <label class="label" for="mock-id">{{ t('login.mockIdentity') }}</label>
            <select id="mock-id" v-model="mockIdentity" class="input">
              <option value="new">{{ t('login.mockNew') }}</option>
              <option value="mods">{{ t('login.mockMods') }}</option>
            </select>
          </div>
        </div>
      </div>
      <SourceLink />
    </div>
  </main>
</template>
