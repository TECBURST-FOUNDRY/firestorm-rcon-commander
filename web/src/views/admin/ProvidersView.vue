<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import { copyText } from '../../lib/copyText'
import { useWide } from '../../lib/useMedia'
import { reauthed } from '../../lib/adminReauth'
import { usePicked } from '../../lib/usePicked'
import { ChevronRight, Copy, Pencil, Plus, Power, Trash2, FlaskConical } from 'lucide-vue-next'
import {
  api,
  ApiError,
  isMock,
  type Provider,
  type ProviderInput,
  type ProviderKind,
  type ProvidersAnswer,
  type TestLoginResult,
} from '../../api'
import { errorMessage, iso, isoList } from '../../i18n'
import { scopeText } from '../../lib/useAdminData'
import Dialog from '../../components/Dialog.vue'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { confirm } from '../../components/confirm'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const wide = useWide()
const { item: picked, open: pickedOpen, then } = usePicked<Provider>()
const addOpen = ref(false)
const route = useRoute()
const router = useRouter()
const toasts = useToasts()
const data = ref<ProvidersAnswer | null>(null)
const loadError = ref('')
const busy = ref(false)
const open = ref(false)
const editing = ref<Provider | null>(null)
const kind = ref<ProviderKind>('oidc')
const f = ref({
  id: '',
  name: '',
  issuer: '',
  clientId: '',
  clientSecret: '',
  scopes: 'openid profile email',
  groupClaim: 'groups',
  domains: '',
  guildId: '',
})
const formError = ref('')
const secretError = ref('') // the refusal of a changed issuer without a new secret, shown at the secret field
const result = ref<TestLoginResult | null>(null)
const resultOpen = ref(false)

async function load() {
  loadError.value = ''
  try {
    data.value = await api.providers()
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(async () => {
  await load()
  if (route.query.test) {
    // back from a test login at the provider
    try {
      result.value = await api.testResult()
      resultOpen.value = true
    } catch (e) {
      toasts.error(errorMessage(e))
    }
    await router.replace('/providers')
  }
})

// the URI to register, known before the provider exists: the public URL, the callback path and the id being typed
const redirectPreview = computed(() => {
  if (!data.value?.callbackBase) return ''
  if (editing.value) return editing.value.redirectUri
  return data.value.callbackBase + (kind.value === 'discord' ? 'discord' : f.value.id.trim() || slug(f.value.name))
})
const hasDiscord = computed(() => !!data.value?.providers.some((p) => p.kind === 'discord'))
const slug = (n: string) =>
  n
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 24)

function openForm(k: ProviderKind, p: Provider | null) {
  editing.value = p
  kind.value = p?.kind ?? k
  formError.value = ''
  secretError.value = ''
  f.value = {
    id: p?.id ?? '',
    name: p?.name ?? (k === 'discord' ? 'Discord' : ''),
    issuer: p?.issuer ?? '',
    clientId: p?.clientId ?? '',
    clientSecret: '',
    scopes: (p?.scopes ?? ['openid', 'profile', 'email']).join(' '),
    groupClaim: p?.groupClaim ?? 'groups',
    domains: (p?.allowedEmailDomains ?? []).join(' '),
    guildId: p?.guildId ?? '',
  }
  open.value = true
}
const words = (s: string) => s.split(/[\s,]+/).filter(Boolean)

// a changed issuer needs a new secret in the same request: the stored one belongs to the old issuer
const issuerChanged = computed(
  () => !!editing.value && kind.value === 'oidc' && f.value.issuer.trim() !== (editing.value.issuer ?? ''),
)

async function save() {
  formError.value = ''
  secretError.value = ''
  const v = f.value
  if (
    !v.name.trim() ||
    !v.clientId.trim() ||
    (!editing.value && !v.clientSecret) ||
    (kind.value === 'oidc' && !v.issuer.trim()) ||
    (kind.value === 'discord' && !v.guildId.trim())
  ) {
    formError.value = t('providers.errRequired')
    return
  }
  if (issuerChanged.value && !v.clientSecret) {
    secretError.value = t('providers.secretRequired')
    return
  }
  const input: ProviderInput = { name: v.name.trim(), clientId: v.clientId.trim() }
  if (v.clientSecret) input.clientSecret = v.clientSecret
  if (kind.value === 'oidc')
    Object.assign(input, {
      issuer: v.issuer.trim(),
      scopes: words(v.scopes),
      groupClaim: v.groupClaim.trim(),
      allowedEmailDomains: words(v.domains),
    })
  else input.guildId = v.guildId.trim()
  busy.value = true
  try {
    const sent = await reauthed(() =>
      editing.value
        ? api.patchProvider(editing.value.id, input)
        : api.createProvider({
            ...input,
            kind: kind.value,
            id: kind.value === 'oidc' ? v.id.trim() || slug(v.name) : undefined,
          }),
    )
    if (!sent) return // the check was cancelled: the form stays as it is
    open.value = false
    toasts.ok(t('providers.saved'))
    await load()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'bad_request' && e.params.field === 'clientSecret')
      secretError.value = t('providers.secretRequired')
    else formError.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}

async function run(fn: () => Promise<unknown>, ok: string) {
  busy.value = true
  try {
    if (!(await reauthed(fn))) return
    toasts.ok(ok)
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
    await load()
  }
}
const toggle = (p: Provider) => run(() => api.patchProvider(p.id, { enabled: !p.enabled }), t('providers.saved'))
async function remove(p: Provider) {
  if (
    !(await confirm({
      title: t('providers.deleteTitle', { name: p.name }),
      body: t('providers.deleteBody'),
      confirmLabel: t('providers.delete'),
      danger: true,
    }))
  )
    return
  await run(() => api.deleteProvider(p.id), t('providers.deleted'))
}
async function test(p: Provider) {
  busy.value = true
  try {
    const { url } = await api.testProvider(p.id)
    if (isMock) {
      result.value = await api.testResult()
      resultOpen.value = true
    } else window.location.assign(url)
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
async function localSwitch() {
  const on = !data.value!.localLogin
  if (
    !on &&
    !(await confirm({
      title: t('providers.localOffTitle'),
      body: t('providers.localOffBody'),
      confirmLabel: t('providers.turnOff'),
      danger: true,
    }))
  )
    return
  await run(() => api.setLocalLogin(on), t('providers.saved'))
}
async function copy(text: string) {
  if (await copyText(text)) toasts.ok(t('providers.copied'))
  else toasts.info(t('sensitive.copyManual'))
}
const where = (sc: TestLoginResult['bindings'][number]['scope']) =>
  scopeText(
    sc,
    (id) => id,
    t('scope.kind_all'),
    (k) => t(`scope.kind_${k}`),
  )
</script>

<template>
  <section>
    <PageHeader v-if="wide" :title="t('providers.title')" :intro="t('providers.intro')">
      <template #actions>
        <button type="button" class="btn btn-primary" data-testid="add-oidc" @click="openForm('oidc', null)">
          <Plus :size="18" aria-hidden="true" />{{ t('providers.addOidc') }}
        </button>
        <button
          v-if="!hasDiscord"
          type="button"
          class="btn"
          data-testid="add-discord"
          @click="openForm('discord', null)"
        >
          <Plus :size="18" aria-hidden="true" />{{ t('providers.addDiscord') }}
        </button>
      </template>
    </PageHeader>
    <PageHeader
      v-else
      :title="t('providers.title')"
      :intro="t('providers.intro')"
      :action="hasDiscord ? t('providers.addOidc') : t('providers.add')"
      :icon="Plus"
      testid="add-provider"
      @action="hasDiscord ? openForm('oidc', null) : (addOpen = true)"
    />

    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
      <span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">
        {{ t('common.retry') }}
      </button>
    </div>
    <div v-else-if="!data" class="flex flex-col gap-2" aria-busy="true">
      <div v-for="i in 3" :key="i" class="skeleton h-20" />
    </div>
    <template v-else>
      <div class="card mb-4 flex flex-col gap-1 px-3.5 py-2.5 lg:gap-2 lg:p-4">
        <h2 class="m-0 font-bold lg:text-base">{{ t('providers.publicUrl') }}</h2>
        <p v-if="!data.publicUrl" class="m-0 text-warn-text" role="status" data-testid="no-public-url">
          {{ t('providers.publicUrlMissing') }}
        </p>
        <template v-else>
          <p class="m-0 mono break-all">{{ data.publicUrl }}</p>
        </template>
      </div>

      <p v-if="!data.providers.length" class="card m-0 p-4 text-muted" role="status">{{ t('providers.empty') }}</p>
      <ul v-else-if="!wide" class="list" data-testid="provider-list">
        <li v-for="p in data.providers" :key="p.id" :data-testid="`provider-row-${p.id}`">
          <button type="button" class="row row-2" aria-haspopup="dialog" @click="picked = p">
            <span class="min-w-0 flex-1"
              ><span class="row-title flex items-center gap-2"
                ><span class="truncate" dir="auto">{{ bidiSafe(p.name) }}</span
                ><ManagedBadge compact v-if="p.managed" :id="`managed-provider-${p.id}`" /></span
              ><span class="row-sub block truncate"
                >{{ t(`providers.kind_${p.kind}`) }} · {{ t('providers.linked', { n: p.users }) }}</span
              ></span
            ><span class="badge" :class="p.enabled ? 'badge-ok' : ''">{{
              p.enabled ? t('providers.enabled') : t('providers.disabled')
            }}</span
            ><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true" />
          </button>
        </li>
      </ul>
      <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="provider-list">
        <li
          v-for="p in data.providers"
          :key="p.id"
          class="card flex flex-wrap items-center gap-x-4 gap-y-2 p-3"
          :data-testid="`provider-row-${p.id}`"
        >
          <div class="min-w-0 flex-1 basis-56">
            <p class="m-0 flex flex-wrap items-center gap-x-2 font-bold">
              <bdi>{{ bidiSafe(p.name) }}</bdi><ManagedBadge v-if="p.managed" :id="`managed-provider-${p.id}`" />
            </p>
            <p class="m-0 mono text-muted">{{ t(`providers.kind_${p.kind}`) }} · {{ p.id }}</p>
            <p class="m-0 text-muted">{{ t('providers.linked', { n: p.users }) }}</p>
          </div>
          <span class="badge" :class="p.enabled ? 'badge-ok' : ''">{{
            p.enabled ? t('providers.enabled') : t('providers.disabled')
          }}</span>
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              class="btn"
              :disabled="busy || p.managed"
              :aria-describedby="p.managed ? `managed-provider-${p.id}` : undefined"
              :data-testid="`toggle-${p.id}`"
              @click="toggle(p)"
            >
              {{ p.enabled ? t('providers.disable') : t('providers.enable') }}
            </button>
            <button type="button" class="btn" :disabled="busy" :data-testid="`test-${p.id}`" @click="test(p)">
              <FlaskConical :size="18" aria-hidden="true" />{{ t('providers.test') }}
            </button>
            <button
              type="button"
              class="btn btn-icon"
              :aria-label="t('providers.edit')"
              :disabled="p.managed"
              :aria-describedby="p.managed ? `managed-provider-${p.id}` : undefined"
              @click="openForm(p.kind, p)"
            >
              <Pencil :size="18" aria-hidden="true" />
            </button>
            <button
              type="button"
              class="btn btn-icon"
              :aria-label="t('providers.delete')"
              :disabled="p.managed"
              :aria-describedby="p.managed ? `managed-provider-${p.id}` : undefined"
              @click="remove(p)"
            >
              <Trash2 :size="18" aria-hidden="true" />
            </button>
          </div>
          <div v-if="p.redirectUri" class="flex basis-full flex-wrap items-center gap-2">
            <span class="text-muted">{{ t('providers.redirectUri') }}</span>
            <code class="mono min-w-0 flex-1 break-all" :data-testid="`redirect-uri-${p.id}`">{{ p.redirectUri }}</code>
            <button type="button" class="btn" :data-testid="`copy-redirect-${p.id}`" @click="copy(p.redirectUri)">
              <Copy :size="18" aria-hidden="true" />{{ t('providers.copy') }}
            </button>
          </div>
        </li>
      </ul>

      <div class="card mt-6 flex flex-col gap-2 p-4">
        <h2 class="m-0 flex flex-wrap items-center gap-x-3 text-base font-bold">
          {{ t('providers.localLogin')
          }}<ManagedBadge v-if="data.localLoginManaged && !data.brokenState" id="managed-local-login" />
        </h2>
        <p
          v-if="data.brokenState"
          id="managed-local-login"
          class="m-0 max-w-prose text-warn"
          role="alert"
          data-testid="state-broken"
        >
          {{ t('errors.config_state_broken', { key: data.brokenState }) }}
        </p>
        <p class="m-0 max-w-prose text-muted">{{ t('providers.localLoginHint') }}</p>
        <p class="m-0 font-semibold" data-testid="local-state">
          {{ data.localLogin ? t('providers.localOn') : t('providers.localOff') }}
        </p>
        <button
          type="button"
          class="btn self-start"
          :disabled="busy || data.localLoginManaged"
          :aria-describedby="data.localLoginManaged ? 'managed-local-login' : undefined"
          data-testid="local-switch"
          @click="localSwitch"
        >
          {{ data.localLogin ? t('providers.turnOff') : t('providers.turnOn') }}
        </button>
      </div>
    </template>

    <Dialog v-model="addOpen" :title="t('providers.add')">
      <div class="list">
        <button
          type="button"
          class="row"
          data-testid="add-oidc"
          @click="
            () => {
              addOpen = false
              openForm('oidc', null)
            }
          "
        >
          <span class="row-title">OpenID Connect</span><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="row"
          data-testid="add-discord"
          @click="
            () => {
              addOpen = false
              openForm('discord', null)
            }
          "
        >
          <span class="row-title">Discord</span><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
      </div>
    </Dialog>
    <Dialog
      v-model="pickedOpen"
      :title="iso(picked?.name ?? '')"
      :description="picked ? isoList([t(`providers.kind_${picked.kind}`), picked.id], ' · ') : ''"
    >
      <div v-if="picked" class="grid gap-3">
        <p v-if="picked.managed" class="m-0"><ManagedBadge id="managed-picked" /></p>
        <div class="list">
          <button type="button" class="row" :disabled="busy" :data-testid="`test-${picked.id}`" @click="then(test)">
            <FlaskConical :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
              t('providers.test')
            }}</span>
          </button>
          <button
            type="button"
            class="row"
            :disabled="picked.managed"
            :aria-describedby="picked.managed ? 'managed-picked' : undefined"
            @click="then((x) => openForm(x.kind, x))"
          >
            <Pencil :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
              t('providers.edit')
            }}</span
            ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
          </button>
          <button
            type="button"
            class="row"
            :disabled="busy || picked.managed"
            :aria-describedby="picked.managed ? 'managed-picked' : undefined"
            :data-testid="`toggle-${picked.id}`"
            @click="then(toggle)"
          >
            <Power :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
              picked.enabled ? t('providers.disable') : t('providers.enable')
            }}</span>
          </button>
          <button
            type="button"
            class="row row-danger"
            :disabled="picked.managed"
            :aria-describedby="picked.managed ? 'managed-picked' : undefined"
            @click="then(remove)"
          >
            <Trash2 :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
              t('providers.delete')
            }}</span>
          </button>
        </div>
        <div v-if="picked.redirectUri">
          <p class="list-head">{{ t('providers.redirectUri') }}</p>
          <div class="card flex items-center gap-2 py-1.5 ps-3.5 pe-1.5">
            <code class="mono min-w-0 flex-1 break-all" :data-testid="`redirect-uri-${picked.id}`">{{
              picked.redirectUri
            }}</code><button
              type="button"
              class="btn btn-ghost btn-icon flex-none"
              :aria-label="t('providers.copy')"
              :data-testid="`copy-redirect-${picked.id}`"
              @click="copy(picked.redirectUri)"
            >
              <Copy :size="18" aria-hidden="true" />
            </button>
          </div>
        </div>
      </div>
    </Dialog>

    <Dialog
      v-model="open"
      :title="editing ? t('providers.editTitle', { name: editing.name }) : t(`providers.new_${kind}`)"
      wide
    >
      <form class="flex flex-col gap-4" novalidate autocomplete="off" @submit.prevent="save">
        <p v-if="formError" class="field-error !mt-0" role="alert" data-testid="provider-error">{{ formError }}</p>
        <div v-if="redirectPreview">
          <span class="label">{{ t('providers.redirectUri') }}</span>
          <div class="flex flex-wrap items-center gap-2">
            <code class="mono min-w-0 flex-1 break-all" data-testid="redirect-preview">{{ redirectPreview }}</code>
            <button type="button" class="btn" @click="copy(redirectPreview)">
              <Copy :size="18" aria-hidden="true" />{{ t('providers.copy') }}
            </button>
          </div>
        </div>
        <div>
          <label class="label" for="pv-name">{{ t('providers.name') }}</label><input
            id="pv-name"
            v-model="f.name"
            class="input"
            type="text"
            maxlength="48"
            autocomplete="off"
          />
        </div>
        <div v-if="kind === 'oidc' && !editing">
          <label class="label" for="pv-id">{{ t('providers.id') }}</label>
          <input
            id="pv-id"
            v-model="f.id"
            class="input mono"
            type="text"
            :placeholder="slug(f.name)"
            maxlength="24"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
          />
          <p class="hint">{{ t('providers.idHint') }}</p>
        </div>
        <div v-if="kind === 'oidc'">
          <label class="label" for="pv-issuer">{{ t('providers.issuer') }}</label>
          <input
            id="pv-issuer"
            v-model="f.issuer"
            class="input"
            type="url"
            :disabled="!!editing?.issuerLocked"
            autocomplete="off"
            spellcheck="false"
            placeholder="https://id.example.org/realms/main"
          />
          <p class="hint">{{ editing?.issuerLocked ? t('providers.issuerLocked') : t('providers.issuerHint') }}</p>
        </div>
        <div v-else>
          <label class="label" for="pv-guild">{{ t('providers.guildId') }}</label>
          <input
            id="pv-guild"
            v-model="f.guildId"
            class="input mono"
            type="text"
            inputmode="numeric"
            autocomplete="off"
          />
          <p class="hint">{{ t('providers.guildHint') }}</p>
        </div>
        <div>
          <label class="label" for="pv-cid">{{ t('providers.clientId') }}</label><input
            id="pv-cid"
            v-model="f.clientId"
            class="input mono"
            type="text"
            autocomplete="off"
            spellcheck="false"
          />
        </div>
        <div>
          <label class="label" for="pv-secret">{{ t('providers.clientSecret') }}</label>
          <input
            id="pv-secret"
            v-model="f.clientSecret"
            class="input mono"
            type="password"
            autocomplete="new-password"
            spellcheck="false"
            :placeholder="editing?.clientSecretSet ? '••••••••' : ''"
            :aria-invalid="!!secretError"
            :aria-describedby="secretError ? 'pv-secret-error' : undefined"
            data-testid="pv-secret"
            @input="secretError = ''"
          />
          <p v-if="secretError" id="pv-secret-error" class="field-error" role="alert" data-testid="pv-secret-error">
            {{ secretError }}
          </p>
          <p v-else class="hint">
            {{
              issuerChanged
                ? t('providers.secretIssuer')
                : editing
                  ? t('providers.secretKeep')
                  : t('providers.secretHint')
            }}
          </p>
        </div>
        <template v-if="kind === 'oidc'">
          <div>
            <label class="label" for="pv-scopes">{{ t('providers.scopes') }}</label><input
              id="pv-scopes"
              v-model="f.scopes"
              class="input mono"
              type="text"
              autocomplete="off"
              aria-describedby="pv-scopes-h"
            />
            <p id="pv-scopes-h" class="hint">{{ t('providers.scopesHint') }}</p>
          </div>
          <div>
            <label class="label" for="pv-claim">{{ t('providers.groupClaim') }}</label>
            <input id="pv-claim" v-model="f.groupClaim" class="input mono" type="text" autocomplete="off" />
            <p class="hint">{{ t('providers.groupClaimHint') }}</p>
          </div>
          <div>
            <label class="label" for="pv-domains">{{ t('providers.emailDomains') }}</label>
            <input
              id="pv-domains"
              v-model="f.domains"
              class="input mono"
              type="text"
              autocomplete="off"
              placeholder="example.org"
            />
            <p class="hint">{{ t('providers.emailDomainsHint') }}</p>
          </div>
        </template>
        <div class="flex flex-wrap justify-end gap-2">
          <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="busy" data-testid="provider-save">
            {{ t('providers.save') }}
          </button>
        </div>
      </form>
    </Dialog>

    <Dialog v-model="resultOpen" :title="t('test.title')" wide>
      <div v-if="result" class="flex flex-col gap-3" data-testid="test-result">
        <p v-if="result.error" class="field-error !mt-0" role="alert">{{ t('test.failed', { code: result.error }) }}</p>
        <dl class="m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
          <dt class="text-muted">{{ t('test.subject') }}</dt>
          <dd class="m-0 mono break-all">{{ result.subject || '–' }}</dd>
          <dt class="text-muted">{{ t('test.name') }}</dt>
          <dd class="m-0" dir="auto">{{ bidiSafe(result.name || '–') }}</dd>
          <dt class="text-muted">{{ t('test.email') }}</dt>
          <dd class="m-0 break-all" dir="ltr">{{ result.email || '–' }}</dd>
          <dt v-if="result.linkedUser" class="text-muted">{{ t('test.linked') }}</dt>
          <dd v-if="result.linkedUser" class="m-0 mono">{{ result.linkedUser }}</dd>
        </dl>
        <div>
          <h3 class="m-0 text-base font-bold">{{ t('test.groups') }}</h3>
          <p v-if="!result.groups.length" class="m-0 text-muted">{{ t('test.noGroups') }}</p>
          <ul v-else class="m-0 flex list-none flex-wrap gap-1 p-0">
            <li v-for="g in result.groups" :key="g">
              <RouterLink
                :to="{ path: '/groups', query: { subject: g } }"
                class="badge mono whitespace-normal break-all no-underline"
                :title="t('test.bindThis')"
                >{{ g }}</RouterLink
              >
            </li>
          </ul>
        </div>
        <div>
          <h3 class="m-0 text-base font-bold">{{ t('test.bindings') }}</h3>
          <p v-if="!result.bindings.length" class="m-0 text-muted" role="status">{{ t('test.noBindings') }}</p>
          <ul v-else class="m-0 flex list-none flex-col gap-1 p-0">
            <li v-for="(b, i) in result.bindings" :key="i">
              <bdi>{{ bidiSafe(b.roleName) }}</bdi> · {{ bidiSafe(where(b.scope)) }}
              <span class="mono text-muted">({{ b.subject }})</span>
            </li>
          </ul>
        </div>
        <p class="hint !mt-0">{{ t('test.nothingStored') }}</p>
      </div>
    </Dialog>
  </section>
</template>
