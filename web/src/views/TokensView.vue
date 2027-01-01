<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// API tokens for scripts: each has its own role and scope (never more than its maker holds), an expiry, and is shown
// once. A token is sent as "Authorization: Bearer <token>".
import { bidiSafe } from '../i18n/bidi'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../components/PageHeader.vue'
import { Plus, Trash2, X } from 'lucide-vue-next'
import { api, type Scope, type TokenInfo, type TokenOptions } from '../api'
import { errorMessage, grantErrorMessage } from '../i18n'
import { fmtDateTime, fmtRelative } from '../lib/format'
import { scopeText } from '../lib/useAdminData'
import { reauthResult, useReauth } from '../lib/useReauth'
import BindingForm from '../components/BindingForm.vue'
import Dialog from '../components/Dialog.vue'
import ReauthDialog from '../components/ReauthDialog.vue'
import SecretOnceDialog from '../components/SecretOnceDialog.vue'
import { confirm } from '../components/confirm'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'

const { t } = useI18n()
const auth = useAuth()
const toasts = useToasts()
const reauth = useReauth()
const tokens = ref<TokenInfo[]>([])
const loaded = ref(false)
const loadError = ref('')
const options = ref<TokenOptions>({ roles: [], servers: [], tags: [], users: [] })
const createOpen = ref(false)
const name = ref('')
const days = ref(90)
const service = ref(false)
const picked = ref<{ roleId: string; scope: Scope }[]>([])
const error = ref('')
const busy = ref(false)
const secret = ref('')
const secretOpen = ref(false)
const hasTotp = ref(false)
const hasPasskey = ref(false)
const canService = computed(() => auth.canGlobal('rbac.manage'))
const serverName = (id: string) => options.value.servers.find((s) => s.id === id)?.name ?? id
const where = (sc: Scope) => scopeText(sc, serverName, t('scope.kind_all'), (k) => t(`scope.kind_${k}`))
const roleName = (id: string) => options.value.roles.find((r) => r.id === id)?.name ?? id

async function load() {
  try {
    tokens.value = await api.tokens()
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loaded.value = true
  }
}
onMounted(async () => {
  const back = reauthResult() // the way back from the provider login again
  if (back === 'ok') toasts.ok(t('reauth.providerDone'))
  else if (back === 'error') toasts.error(t('reauth.providerFailed'))
  await load()
  try {
    options.value = await api.tokenOptions()
  } catch {
    /* the form shows nothing to pick */
  }
  try {
    const s = await api.security()
    hasTotp.value = s.totp
    hasPasskey.value = s.passkeys.length > 0
  } catch {
    /* provider account */
  }
})
function openCreate() {
  name.value = ''
  days.value = 90
  service.value = false
  picked.value = []
  error.value = ''
  createOpen.value = true
}
function addBinding(b: { roleId: string; scope: Scope }) {
  picked.value.push(b)
  error.value = ''
}
async function create() {
  error.value = ''
  if (!name.value.trim()) {
    error.value = t('tokens.errName')
    return
  }
  if (!picked.value.length) {
    error.value = t('tokens.errAccess')
    return
  }
  busy.value = true
  try {
    const r = await reauth.guarded(() =>
      api.createToken({
        name: name.value.trim(),
        expiresInDays: days.value,
        service: service.value,
        bindings: picked.value,
      }),
    )
    if (!r) return
    secret.value = r.token
    createOpen.value = false
    secretOpen.value = true
    await load()
  } catch (e) {
    error.value = grantErrorMessage(e, false)
  } finally {
    busy.value = false
  }
}
async function revoke(tk: TokenInfo) {
  if (
    !(await confirm({
      title: t('tokens.revokeTitle', { name: tk.name }),
      body: t('tokens.revokeBody'),
      confirmLabel: t('tokens.revoke'),
      danger: true,
    }))
  )
    return
  try {
    await api.revokeToken(tk.id)
    toasts.ok(t('tokens.revoked'))
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  }
}
const example = computed(() => `curl -H "Authorization: Bearer ${secret.value}" ${location.origin}/api/servers`)
</script>

<template>
  <section class="mx-auto flex max-w-3xl flex-col gap-4">
    <PageHeader
      flush
      :title="t('tokens.title')"
      :intro="t('tokens.intro')"
      :action="t('tokens.new')"
      :icon="Plus"
      testid="token-new"
      @action="openCreate"
    />
    <p v-if="loadError" class="field-error" role="alert">{{ loadError }}</p>
    <div v-if="!loaded" class="skeleton h-32" aria-busy="true" />
    <p v-else-if="!tokens.length" class="card m-0 p-4 text-muted" role="status" data-testid="token-empty">
      {{ t('tokens.empty') }}
    </p>
    <ul v-else class="m-0 flex list-none flex-col gap-3 p-0" data-testid="token-list">
      <li v-for="tk in tokens" :key="tk.id" class="card flex flex-col gap-2 p-4" :data-testid="`token-${tk.id}`">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="m-0 min-w-0 flex-1 basis-40 break-words text-lg font-bold" dir="auto">{{ bidiSafe(tk.name) }}</h2>
          <span
            class="badge"
            :class="tk.status === 'live' ? 'badge-accent' : ''"
            :data-testid="`token-status-${tk.id}`"
            >{{ t(`tokens.status_${tk.status}`) }}</span
          >
          <button
            v-if="tk.status === 'live'"
            type="button"
            class="btn btn-outline-danger"
            :aria-label="t('tokens.revokeAria', { name: tk.name })"
            data-testid="token-revoke"
            @click="revoke(tk)"
          >
            <Trash2 :size="18" aria-hidden="true" />{{ t('tokens.revoke') }}
          </button>
        </div>
        <p class="m-0 text-muted">
          {{ tk.service ? t('tokens.service') : t('tokens.ownedBy', { name: tk.owner }) }} ·
          {{ t('tokens.expires', { when: fmtDateTime(tk.expiresAt) }) }} ·
          {{ tk.lastUsedAt ? t('tokens.lastUsed', { when: fmtRelative(tk.lastUsedAt) }) : t('tokens.neverUsed') }}
        </p>
        <ul class="m-0 flex list-none flex-wrap gap-2 p-0">
          <li v-for="b in tk.bindings" :key="b.id" class="badge">
            <bdi>{{ bidiSafe(b.roleName) }}</bdi> · {{ bidiSafe(where(b.scope)) }}
          </li>
        </ul>
      </li>
    </ul>

    <Dialog v-model="createOpen" :title="t('tokens.newTitle')" wide>
      <form class="flex flex-col gap-4" novalidate @submit.prevent="create">
        <div class="flex flex-wrap gap-3">
          <div class="min-w-0 flex-1 basis-48">
            <label class="label" for="tk-name">{{ t('tokens.name') }}</label>
            <input
              id="tk-name"
              v-model="name"
              class="input"
              type="text"
              maxlength="64"
              autocomplete="off"
              data-testid="token-name"
            />
          </div>
          <div class="basis-40">
            <label class="label" for="tk-days">{{ t('tokens.lifetime') }}</label>
            <select id="tk-days" v-model.number="days" class="input" data-testid="token-days">
              <option :value="30">{{ t('tokens.days', { n: 30 }) }}</option>
              <option :value="90">{{ t('tokens.days', { n: 90 }) }}</option>
              <option :value="180">{{ t('tokens.days', { n: 180 }) }}</option>
              <option :value="365">{{ t('tokens.days', { n: 365 }) }}</option>
            </select>
          </div>
        </div>
        <label v-if="canService" class="flex items-start gap-3">
          <input
            v-model="service"
            type="checkbox"
            class="mt-0.5 h-[22px] w-[22px] flex-none accent-[var(--accent)]"
            aria-describedby="tk-svc-hint"
            data-testid="token-service"
          />
          <span
            ><span class="font-semibold">{{ t('tokens.serviceAccount') }}</span
            ><span id="tk-svc-hint" class="block text-muted">{{ t('tokens.serviceHint') }}</span></span
          >
        </label>
        <fieldset class="card m-0 min-w-0 p-3">
          <legend class="px-1 font-bold">{{ t('tokens.access') }}</legend>
          <p class="m-0 mb-2 text-muted">{{ t('tokens.accessHint') }}</p>
          <ul v-if="picked.length" class="m-0 mb-3 flex list-none flex-col gap-1 p-0" data-testid="token-picked">
            <li
              v-for="(b, i) in picked"
              :key="i"
              class="flex items-center gap-2 rounded-lg border border-border px-3 py-1.5"
            >
              <span class="min-w-0 flex-1"
                ><bdi>{{ bidiSafe(roleName(b.roleId)) }}</bdi> · {{ bidiSafe(where(b.scope)) }}</span
              >
              <button
                type="button"
                class="btn btn-ghost btn-icon"
                :aria-label="t('common.remove')"
                @click="picked.splice(i, 1)"
              >
                <X :size="18" aria-hidden="true" />
              </button>
            </li>
          </ul>
          <BindingForm
            v-if="options.roles.length"
            :roles="options.roles"
            :targets="options"
            id-prefix="tk"
            :submit-label="t('tokens.addAccess')"
            @submit="addBinding"
          />
        </fieldset>
        <p v-if="error" class="field-error !mt-0" role="alert" data-testid="token-error">{{ error }}</p>
        <button type="submit" class="btn btn-primary self-start" :disabled="busy" data-testid="token-create">
          {{ t('tokens.create') }}
        </button>
      </form>
    </Dialog>
    <SecretOnceDialog
      v-model="secretOpen"
      :title="t('tokens.createdTitle')"
      :intro="t('tokens.createdIntro')"
      :warning="t('tokens.createdWarning')"
      :lines="[secret]"
      :extra="example"
    />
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
