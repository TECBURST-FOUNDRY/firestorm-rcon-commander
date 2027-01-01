<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The account's own security: authenticator app, passkeys, recovery codes and sessions. A login that must still enrol a
// second factor ("enrol" stage) can use this page and nothing else.
import { bidiSafe } from '../i18n/bidi'
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import PageHeader from '../components/PageHeader.vue'
import {
  Fingerprint,
  KeyRound,
  Loader2,
  LogOut,
  Plus,
  ShieldCheck,
  Smartphone,
  TriangleAlert,
  Trash2,
} from 'lucide-vue-next'
import { api, type Security, type SessionRow, type TotpSetup } from '../api'
import { errorMessage } from '../i18n'
import { fmtDateTime, fmtRelative } from '../lib/format'
import { useFirstFactor } from '../lib/firstFactor'
import { createPasskey, webauthnSupported } from '../lib/webauthn'
import { reauthResult, useReauth } from '../lib/useReauth'
import ReauthDialog from '../components/ReauthDialog.vue'
import Dialog from '../components/Dialog.vue'
import SecretOnceDialog from '../components/SecretOnceDialog.vue'
import { confirm } from '../components/confirm'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'

const { t } = useI18n()
const router = useRouter()
const auth = useAuth()
const toasts = useToasts()
const reauth = useReauth()
const sec = ref<Security | null>(null)
const sessions = ref<SessionRow[]>([])
const loadError = ref('')
const busy = ref(false)
const setup = ref<TotpSetup | null>(null)
const code = ref('')
const codeError = ref('')
const passkeyName = ref('')

const enrolOnly = computed(() => auth.me?.stage === 'enrol')

const {
  codes,
  codesOpen,
  added,
  closed: codesClosed,
  renewed,
  done,
  notices,
} = useFirstFactor({
  enrolOnly: () => enrolOnly.value,
  refresh: () => auth.load(),
  reload: load,
  leave: () => router.replace('/'),
})

async function load() {
  try {
    sec.value = await api.security()
    if (sec.value.provider === 'local' && !enrolOnly.value) sessions.value = await api.accountSessions()
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(() => {
  const back = reauthResult() // the way back from a provider login again
  if (back === 'ok') toasts.ok(t('reauth.providerDone'))
  else if (back === 'error') toasts.error(t('reauth.providerFailed'))
  void load()
})

/** Run a change that may ask for a fresh check; a refusal is a message. */
async function run<T>(fn: () => Promise<T>, ok?: string): Promise<T | undefined> {
  busy.value = true
  try {
    const r = await reauth.guarded(fn)
    if (r !== undefined && ok) toasts.ok(ok)
    return r
  } catch (e) {
    toasts.error(errorMessage(e))
    return undefined
  } finally {
    busy.value = false
    await load()
  }
}

async function startTotp() {
  const r = await run(() => api.totpBegin())
  if (r) {
    setup.value = r
    code.value = ''
    codeError.value = ''
  }
}
async function confirmTotp() {
  if (!/^\d{6}$/.test(code.value.trim())) {
    codeError.value = t('twofactor.errCode')
    return
  }
  busy.value = true
  codeError.value = ''
  try {
    const r = await api.totpConfirm(code.value.trim())
    setup.value = null
    code.value = ''
    toasts.ok(t('twofactor.totpOn'))
    await added(r).catch((e: unknown) => toasts.error(errorMessage(e))) // the form of the code is gone
  } catch (e) {
    codeError.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
async function removeTotp() {
  if (
    !(await confirm({
      title: t('twofactor.removeTotpTitle'),
      body: t('twofactor.removeTotpBody'),
      confirmLabel: t('twofactor.remove'),
      danger: true,
    }))
  )
    return
  await run(() => api.totpRemove(), t('twofactor.totpOff'))
}
async function addPasskey() {
  const name = passkeyName.value.trim() || t('passkey.defaultName')
  busy.value = true
  try {
    const opts = await reauth.guarded(() => api.passkeyAddBegin(name))
    if (opts === undefined) return
    const answer = await createPasskey(opts)
    const r = await api.passkeyAddFinish(answer)
    passkeyName.value = ''
    toasts.ok(t('passkey.added'))
    await added(r)
  } catch (e) {
    if ((e as DOMException)?.name === 'NotAllowedError' || (e as DOMException)?.name === 'AbortError')
      toasts.info(t('passkey.cancelled'))
    else toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
async function removePasskey(id: number, name: string) {
  if (
    !(await confirm({
      title: t('passkey.removeTitle', { name }),
      body: t('passkey.removeBody'),
      confirmLabel: t('twofactor.remove'),
      danger: true,
    }))
  )
    return
  await run(() => api.passkeyRemove(id), t('passkey.removed'))
}
const renaming = ref<{ id: number; name: string } | null>(null)
const renameOpen = ref(false)
function renamePasskey(id: number, old: string) {
  renaming.value = { id, name: old }
  renameOpen.value = true
}
async function saveRename() {
  const r = renaming.value
  if (!r || !r.name.trim()) return
  renameOpen.value = false
  await run(() => api.passkeyRename(r.id, r.name.trim()), t('passkey.renamed'))
}
const setLogin = (v: boolean) => run(() => api.setPasskeyLogin(v), v ? t('passkey.loginOn') : t('passkey.loginOff'))
async function regenerate() {
  const r = await run(() => api.recoveryCodes())
  if (r) renewed(r.recoveryCodes)
}
async function signOut(s: SessionRow) {
  if (s.current) {
    if (await auth.logout()) await router.replace('/login')
    return
  }
  await run(() => api.revokeSession(s.id), t('sessions.signedOut'))
}
async function signOutOthers() {
  await run(async () => {
    await api.revokeOtherSessions()
    done('other_sessions')
  }, t('sessions.signedOutOthers'))
}
const methodText = (m: string) =>
  ['password', 'password+totp', 'password+recovery', 'password+passkey', 'passkey', 'provider'].includes(m)
    ? t(`sessions.method_${m.replace('+', '_')}`)
    : m
</script>

<template>
  <section class="mx-auto flex max-w-2xl flex-col gap-3 lg:gap-5">
    <PageHeader flush :title="t('security.title')" :intro="t('security.intro')" />
    <p v-if="loadError" class="field-error" role="alert">{{ loadError }}</p>
    <div v-if="!sec && !loadError" class="skeleton h-40" aria-busy="true" />
    <template v-if="sec">
      <p
        v-if="sec.twoFactorLockedUntil"
        class="m-0 flex items-start gap-2 rounded-xl border border-warn p-3 text-warn"
        role="alert"
        data-testid="totp-locked"
      >
        <TriangleAlert :size="20" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{
          t('security.lockedNote', { when: fmtDateTime(sec.twoFactorLockedUntil) })
        }}</span>
      </p>
      <p
        v-for="n in notices()"
        :key="n"
        class="m-0 flex items-start gap-2 rounded-xl border border-warn p-3 text-warn"
        role="alert"
        :data-testid="`twofactor-${n}`"
      >
        <TriangleAlert :size="20" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{ t(`twofactor.${n}`) }}</span>
      </p>
      <p
        v-if="enrolOnly && !sec.hasSecondFactor"
        class="m-0 flex items-start gap-2 rounded-xl border border-warn p-3 text-warn"
        role="alert"
        data-testid="enrol-required"
      >
        <TriangleAlert :size="20" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{
          t('security.required')
        }}</span>
      </p>
      <p
        v-else-if="sec.breakGlass && !sec.hasSecondFactor"
        class="m-0 flex items-start gap-2 rounded-xl border border-border p-3"
        role="note"
        data-testid="breakglass-hint"
      >
        <ShieldCheck :size="20" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{
          t('security.breakGlassHint')
        }}</span>
      </p>
      <p v-if="sec.provider !== 'local'" class="card m-0 p-4" data-testid="provider-exempt">
        {{ t('security.providerAccount') }}
      </p>

      <template v-else>
        <!-- authenticator app -->
        <section class="card flex flex-col gap-3 p-4" aria-labelledby="totp-h" data-testid="totp-section">
          <h2 id="totp-h" class="m-0 text-lg font-bold">
            <Smartphone :size="20" class="me-1 inline" aria-hidden="true" />{{ t('twofactor.appTitle') }}
          </h2>
          <template v-if="sec.totp">
            <p class="m-0 flex items-center gap-2">
              <span class="badge badge-accent">{{ t('twofactor.on') }}</span>{{ t('twofactor.appOn') }}
            </p>
            <button
              type="button"
              class="btn btn-outline-danger self-start"
              :disabled="busy"
              data-testid="totp-remove"
              @click="removeTotp"
            >
              <Trash2 :size="18" aria-hidden="true" />{{ t('twofactor.removeTotp') }}
            </button>
          </template>
          <template v-else-if="!setup">
            <p class="m-0 text-muted">{{ t('twofactor.appIntro') }}</p>
            <button
              type="button"
              class="btn btn-primary self-start"
              :disabled="busy"
              data-testid="totp-start"
              @click="startTotp"
            >
              <Plus :size="18" aria-hidden="true" />{{ t('twofactor.setUp') }}
            </button>
          </template>
          <form
            v-else
            class="flex flex-col gap-3"
            novalidate
            data-keep
            data-testid="totp-setup"
            @submit.prevent="confirmTotp"
          >
            <p class="m-0">{{ t('twofactor.scan') }}</p>
            <img
              :src="setup.qr"
              :alt="t('twofactor.qrAlt')"
              width="200"
              height="200"
              class="h-auto w-full max-w-[13rem] self-center rounded-xl border border-border bg-white p-2 sm:self-start"
              style="image-rendering: pixelated"
              data-testid="totp-qr"
            />
            <div>
              <p class="m-0 text-muted">{{ t('twofactor.manualKey') }}</p>
              <p class="m-0 select-all break-all font-semibold mono" data-testid="totp-secret">{{ setup.secret }}</p>
            </div>
            <div>
              <label class="label" for="totp-code">{{ t('twofactor.confirmCode') }}</label>
              <input
                id="totp-code"
                v-model="code"
                class="input mono max-w-48"
                type="text"
                inputmode="numeric"
                autocomplete="one-time-code"
                maxlength="8"
                spellcheck="false"
                data-testid="totp-code"
                :aria-invalid="!!codeError"
                :aria-describedby="codeError ? 'totp-err' : undefined"
              />
              <p v-if="codeError" id="totp-err" class="field-error" role="alert">{{ codeError }}</p>
            </div>
            <div class="flex flex-wrap gap-2">
              <button type="submit" class="btn btn-primary" :disabled="busy" data-testid="totp-confirm">
                <Loader2 v-if="busy" :size="18" class="animate-spin" aria-hidden="true" />{{ t('twofactor.activate') }}
              </button>
              <button type="button" class="btn" :disabled="busy" @click="setup = null">{{ t('common.cancel') }}</button>
            </div>
          </form>
        </section>

        <!-- passkeys -->
        <section class="card flex flex-col gap-3 p-4" aria-labelledby="pk-h" data-testid="passkey-section">
          <h2 id="pk-h" class="m-0 text-lg font-bold">
            <Fingerprint :size="20" class="me-1 inline" aria-hidden="true" />{{ t('passkey.title') }}
          </h2>
          <p class="m-0 text-muted">{{ t('passkey.intro') }}</p>
          <p
            v-if="!sec.passkeysAvailable"
            class="m-0 rounded-xl border border-border p-3"
            role="note"
            data-testid="passkeys-unavailable"
          >
            {{ t('passkey.needsPublicUrl') }}
          </p>
          <p v-else-if="!webauthnSupported()" class="m-0 rounded-xl border border-border p-3" role="note">
            {{ t('passkey.unsupported') }}
          </p>
          <ul v-if="sec.passkeys.length" class="m-0 flex list-none flex-col gap-2 p-0" data-testid="passkey-list">
            <li
              v-for="k in sec.passkeys"
              :key="k.id"
              class="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-border p-3"
              :data-testid="`passkey-${k.id}`"
            >
              <span class="min-w-0 flex-1 basis-40"
                ><span class="font-semibold" dir="auto">{{ bidiSafe(k.name) }}</span
                ><span class="block text-muted"
                  >{{ t('passkey.created', { when: fmtDateTime(k.createdAt) }) }} ·
                  {{
                    k.lastUsedAt ? t('passkey.lastUsed', { when: fmtRelative(k.lastUsedAt) }) : t('passkey.neverUsed')
                  }}</span
                ></span
              >
              <button type="button" class="btn" :disabled="busy" @click="renamePasskey(k.id, k.name)">
                {{ t('passkey.rename') }}
              </button>
              <button
                type="button"
                class="btn btn-outline-danger"
                :disabled="busy"
                :aria-label="t('passkey.removeAria', { name: k.name })"
                @click="removePasskey(k.id, k.name)"
              >
                <Trash2 :size="18" aria-hidden="true" />
              </button>
            </li>
          </ul>
          <form
            v-if="sec.passkeysAvailable && webauthnSupported()"
            class="flex flex-wrap items-end gap-2"
            novalidate
            @submit.prevent="addPasskey"
          >
            <div class="min-w-0 flex-1 basis-48">
              <label class="label" for="pk-name">{{ t('passkey.name') }}</label>
              <input
                id="pk-name"
                v-model="passkeyName"
                class="input"
                type="text"
                maxlength="64"
                autocomplete="off"
                :placeholder="t('passkey.defaultName')"
                data-testid="passkey-name"
              />
            </div>
            <button type="submit" class="btn btn-primary" :disabled="busy" data-testid="passkey-add">
              <Plus :size="18" aria-hidden="true" />{{ t('passkey.add') }}
            </button>
          </form>
          <label v-if="sec.passkeys.length" class="flex items-start gap-3">
            <input
              type="checkbox"
              class="mt-0.5 h-[22px] w-[22px] flex-none accent-[var(--accent)]"
              :checked="sec.passkeyLogin"
              :disabled="busy"
              aria-describedby="pk-login-hint"
              data-testid="passkey-login"
              @change="(e) => setLogin((e.target as HTMLInputElement).checked)"
            />
            <span
              ><span class="font-semibold">{{ t('passkey.loginSwitch') }}</span
              ><span id="pk-login-hint" class="block text-muted">{{ t('passkey.loginHint') }}</span></span
            >
          </label>
        </section>

        <!-- recovery codes -->
        <section class="card flex flex-col gap-3 p-4" aria-labelledby="rc-h" data-testid="recovery-section">
          <h2 id="rc-h" class="m-0 text-lg font-bold">
            <KeyRound :size="20" class="me-1 inline" aria-hidden="true" />{{ t('recovery.title') }}
          </h2>
          <p class="m-0 text-muted">{{ t('recovery.intro') }}</p>
          <p v-if="sec.hasSecondFactor" class="m-0" data-testid="recovery-left">
            {{ t('recovery.left', { n: sec.recoveryLeft }, sec.recoveryLeft) }}
          </p>
          <button
            type="button"
            class="btn self-start"
            :disabled="busy || !sec.hasSecondFactor"
            data-testid="recovery-regenerate"
            @click="regenerate"
          >
            {{ t('recovery.regenerate') }}
          </button>
          <p v-if="!sec.hasSecondFactor" class="hint !mt-0">{{ t('recovery.needsFactor') }}</p>
        </section>

        <!-- sessions -->
        <section
          v-if="!enrolOnly"
          class="card flex flex-col gap-3 p-4"
          aria-labelledby="se-h"
          data-testid="sessions-section"
        >
          <h2 id="se-h" class="m-0 text-lg font-bold">{{ t('sessions.title') }}</h2>
          <ul class="m-0 flex list-none flex-col gap-2 p-0">
            <li
              v-for="s in sessions"
              :key="s.id"
              class="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-border p-3"
              :data-testid="`session-${s.id}`"
            >
              <span class="min-w-0 flex-1 basis-40"
                ><span class="font-semibold">{{ s.current ? t('sessions.current') : methodText(s.method) }}</span
                ><span class="block text-muted"
                  >{{ t('sessions.since', { when: fmtDateTime(s.createdAt) }) }} ·
                  {{ t('sessions.until', { when: fmtDateTime(s.expiresAt) }) }}</span
                ></span
              >
              <button
                type="button"
                class="btn"
                :disabled="busy"
                :data-testid="s.current ? 'session-logout' : 'session-revoke'"
                @click="signOut(s)"
              >
                <LogOut :size="18" aria-hidden="true" />{{ t('sessions.signOut') }}
              </button>
            </li>
          </ul>
          <button
            v-if="sessions.length > 1"
            type="button"
            class="btn btn-outline-danger self-start"
            :disabled="busy"
            data-testid="sessions-others"
            @click="signOutOthers"
          >
            {{ t('sessions.signOutOthers') }}
          </button>
        </section>
      </template>
    </template>

    <ReauthDialog
      :open="reauth.state.open"
      :method="reauth.state.method"
      :provider="reauth.state.provider"
      :has-totp="!!sec?.totp"
      :has-passkey="!!sec?.passkeys.length"
      @done="reauth.done"
    />
    <Dialog v-model="renameOpen" :title="t('passkey.renamePrompt')">
      <form v-if="renaming" class="flex flex-col gap-3" novalidate @submit.prevent="saveRename">
        <div>
          <label class="label" for="pk-rename">{{ t('passkey.name') }}</label><input
            id="pk-rename"
            v-model="renaming.name"
            class="input"
            type="text"
            maxlength="64"
            autocomplete="off"
            data-testid="passkey-rename-input"
          />
        </div>
        <button
          type="submit"
          class="btn btn-primary self-start"
          :disabled="!renaming.name.trim()"
          data-testid="passkey-rename-save"
        >
          {{ t('roles.save') }}
        </button>
      </form>
    </Dialog>
    <SecretOnceDialog
      v-model="codesOpen"
      :title="t('recovery.dialogTitle')"
      :intro="t('recovery.dialogIntro')"
      :warning="t('recovery.dialogWarning')"
      :lines="codes"
      @closed="codesClosed"
    />
  </section>
</template>
