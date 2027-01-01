<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, onMounted, ref, watch } from 'vue'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { usePageTitle } from '../../lib/page'
import { reauthed } from '../../lib/adminReauth'
import {
  KeyRound,
  Pencil,
  ShieldOff,
  Plus,
  Power,
  PowerOff,
  ShieldCheck,
  TriangleAlert,
  Trash2,
  UserCheck,
} from 'lucide-vue-next'
import { api, type AdminUser, type Binding } from '../../api'
import { errorMessage, grantErrorMessage, isoList } from '../../i18n'
import { fmtDateTime, fmtRelative } from '../../lib/format'
import { scopeText, useAccessData } from '../../lib/useAdminData'
import BindingForm from '../../components/BindingForm.vue'
import Dialog from '../../components/Dialog.vue'
import InviteLinkDialog from '../../components/InviteLinkDialog.vue'
import UserStatus from '../../components/UserStatus.vue'
import { confirm } from '../../components/confirm'
import { useAuth } from '../../stores/auth'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuth()
const toasts = useToasts()
const { roles, targets, canBind, load: loadAccess } = useAccessData()
const user = ref<AdminUser | null>(null)
usePageTitle(() => user.value?.displayName)
const loadError = ref('')
const name = ref('')
const busy = ref(false)
const addOpen = ref(false)
const link = ref<{ token: string; expiresAt: string } | null>(null)
const linkOpen = ref(false)
const id = computed(() => String(route.params.id))
const isMe = computed(() => user.value?.id === auth.me?.userId)

async function load() {
  loadError.value = ''
  try {
    user.value = await api.user(id.value)
    name.value = user.value.displayName
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(async () => {
  await load()
  try {
    await loadAccess()
  } catch {
    /* read-only */
  }
})
watch(id, load)

const serverName = (sid: string) => targets.value.servers.find((s) => s.id === sid)?.name ?? sid
const where = (b: Binding) => scopeText(b.scope, serverName, t('scope.kind_all'), (k) => t(`scope.kind_${k}`))

/** Run a change; show the server's refusal (lockout, grant ceiling) as a message. */
async function run(fn: () => Promise<unknown>, ok: string, fresh = false) {
  busy.value = true
  try {
    if (fresh) {
      if (!(await reauthed(fn))) return
    } else await fn()
    toasts.ok(ok)
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
    await load()
  } finally {
    busy.value = false
  }
}
const rename = () => run(() => api.patchUser(id.value, { displayName: name.value.trim() }), t('user.renamed'))
async function toggleDisabled() {
  const u = user.value!
  if (
    u.status !== 'disabled' &&
    !(await confirm({
      title: t('user.disableTitle', { name: u.username }),
      body: t('user.disableBody'),
      confirmLabel: t('user.disable'),
      danger: true,
    }))
  )
    return
  await run(
    () => api.patchUser(u.id, { disabled: u.status !== 'disabled' }),
    u.status === 'disabled' ? t('user.enabled') : t('user.disabled'),
    u.status === 'disabled',
  ) // enabling brings access back: a fresh check
}
async function resetTwoFactor() {
  const u = user.value!
  if (
    !(await confirm({
      title: t('user.resetTwoFactorTitle', { name: u.username }),
      body: t('user.resetTwoFactorBody'),
      confirmLabel: t('user.resetTwoFactor'),
      danger: true,
    }))
  )
    return
  busy.value = true
  try {
    if (!(await reauthed(() => api.resetTwoFactor(u.id)))) return
    toasts.ok(t('user.twoFactorReset'))
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
    await load()
  } finally {
    busy.value = false
  }
}
async function remove() {
  const u = user.value!
  if (
    !(await confirm({
      title: t('user.deleteTitle', { name: u.username }),
      body: t('user.deleteBody'),
      confirmLabel: t('user.delete'),
      danger: true,
    }))
  )
    return
  busy.value = true
  try {
    await api.deleteUser(u.id)
    toasts.ok(t('user.deleted'))
    await router.replace('/users')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
async function newLink() {
  const u = user.value!
  busy.value = true
  try {
    const r = await reauthed(() => api.inviteUser(u.id))
    if (!r) return
    link.value = r.value
    linkOpen.value = true
    await load()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
const revokeLink = () => run(() => api.revokeInvite(id.value), t('user.linkRevoked'))
async function addBinding(b: Parameters<typeof api.addBinding>[1]) {
  busy.value = true
  try {
    if (!(await reauthed(() => api.addBinding(id.value, b)))) return
    addOpen.value = false
    toasts.ok(t('user.accessAdded'))
    await load()
  } catch (e) {
    toasts.error(grantErrorMessage(e, auth.me?.provider !== 'local'))
  } finally {
    busy.value = false
  }
}
async function removeBinding(b: Binding) {
  if (
    !(await confirm({
      title: t('user.removeAccessTitle', { role: b.roleName }),
      body: b.inert ? t('user.removeInertBody') : t('user.removeAccessBody'),
      confirmLabel: t('user.removeAccess'),
      danger: true,
    }))
  )
    return
  await run(() => api.removeBinding(b.id), t('user.accessRemoved'))
}
</script>

<template>
  <section v-if="user">
    <RouterLink to="/users" class="mb-2 hidden lg:inline-block">{{ t('user.back') }}</RouterLink>
    <div class="mb-4 flex flex-wrap items-center gap-3">
      <h1 class="m-0 min-w-0 flex-1 text-xl font-extrabold sm:text-2xl">
        <span class="max-lg:sr-only" dir="auto">{{ bidiSafe(user.displayName) }}</span>{{ ' '
        }}<span class="mono text-base font-normal text-muted">{{ bidiSafe(user.username) }}</span>
      </h1>
      <UserStatus :status="user.status" />
    </div>

    <div class="grid gap-4 lg:grid-cols-2">
      <div class="card flex flex-col gap-4 p-4">
        <h2 class="m-0 text-lg font-bold">{{ t('user.account') }}</h2>
        <p class="m-0 text-muted">
          {{
            user.lastLoginAt ? t('users.lastLogin', { when: fmtRelative(user.lastLoginAt) }) : t('users.neverLoggedIn')
          }}
          ·
          {{ t('user.created', { when: fmtDateTime(user.createdAt) }) }}
        </p>
        <form class="flex flex-wrap items-end gap-2" @submit.prevent="rename">
          <div class="min-w-0 flex-1 basis-48">
            <label class="label" for="u-display">{{ t('users.displayName') }}</label>
            <input id="u-display" v-model="name" class="input" type="text" autocomplete="off" maxlength="64" />
          </div>
          <button type="submit" class="btn" :disabled="busy || !name.trim() || name.trim() === user.displayName">
            <Pencil :size="18" aria-hidden="true" />{{ t('user.rename') }}
          </button>
        </form>
        <div class="flex flex-wrap gap-2">
          <button
            v-if="user.status !== 'disabled' && !isMe && user.provider === 'local'"
            type="button"
            class="btn"
            :disabled="busy"
            data-testid="user-link"
            @click="newLink"
          >
            <KeyRound :size="18" aria-hidden="true" />{{
              user.status === 'invited' ? t('user.newLink') : t('user.resetLink')
            }}
          </button>
          <button type="button" class="btn" :disabled="busy" data-testid="user-toggle" @click="toggleDisabled">
            <Power v-if="user.status === 'disabled'" :size="18" aria-hidden="true" /><PowerOff
              v-else
              :size="18"
              aria-hidden="true"
            />{{ user.status === 'disabled' ? t('user.enable') : t('user.disable') }}
          </button>
          <button
            type="button"
            class="btn btn-outline-danger"
            :disabled="busy"
            data-testid="user-delete"
            @click="remove"
          >
            <Trash2 :size="18" aria-hidden="true" />{{ t('user.delete') }}
          </button>
        </div>
        <div
          v-if="user.provider === 'local'"
          class="flex flex-wrap items-center gap-2 rounded-xl border border-border p-3"
          data-testid="user-2fa"
        >
          <p class="m-0 min-w-0 flex-1 basis-48">
            <span class="font-semibold">{{ t('user.twoFactor') }}:</span>
            {{
              user.twoFactor
                ? t('user.twoFactorOn')
                : user.twoFactorRequired
                  ? t('user.twoFactorPending')
                  : t('user.twoFactorOff')
            }}
          </p>
          <p v-if="user.twoFactorLockedUntil" class="m-0 w-full text-warn" role="status" data-testid="user-2fa-locked">
            {{ t('user.twoFactorLocked', { when: fmtDateTime(user.twoFactorLockedUntil) }) }}
          </p>
          <button
            v-if="user.twoFactor && !isMe"
            type="button"
            class="btn"
            :disabled="busy"
            data-testid="user-reset-2fa"
            @click="resetTwoFactor"
          >
            <ShieldOff :size="18" aria-hidden="true" />{{ t('user.resetTwoFactor') }}
          </button>
        </div>
        <p v-if="isMe" class="hint !mt-0">{{ t('user.itsYou') }}</p>
        <div v-if="user.pendingInvite" class="flex flex-wrap items-center gap-2 rounded-xl border border-border p-3">
          <p class="m-0 min-w-0 flex-1 basis-48">
            {{
              t('user.pendingLink', {
                when: fmtDateTime(user.pendingInvite.expiresAt),
                by: user.pendingInvite.createdBy,
              })
            }}
          </p>
          <button
            v-if="!isMe"
            type="button"
            class="btn"
            :disabled="busy"
            data-testid="user-revoke-link"
            @click="revokeLink"
          >
            {{ t('user.revokeLink') }}
          </button>
        </div>
      </div>

      <div class="card flex flex-col gap-3 p-4" data-testid="access-section" aria-labelledby="access-h">
        <div class="flex flex-wrap items-center gap-2">
          <h2 id="access-h" class="m-0 min-w-0 basis-full text-lg font-bold sm:basis-0 sm:flex-1">
            <ShieldCheck :size="20" class="me-1 inline" aria-hidden="true" />{{ t('user.access') }}
          </h2>
          <RouterLink v-if="canBind" :to="{ path: '/access', query: { user: user.id } }" class="btn no-underline"
            ><UserCheck :size="18" aria-hidden="true" />{{ t('user.checkAccess') }}</RouterLink
          >
          <button v-if="canBind" type="button" class="btn btn-primary" data-testid="access-add" @click="addOpen = true">
            <Plus :size="18" aria-hidden="true" />{{ t('user.addAccess') }}
          </button>
        </div>
        <p v-if="!user.bindings.length" class="m-0 rounded-xl border border-border p-3 text-muted" role="status">
          {{ t('user.noAccess') }}
        </p>
        <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="binding-list">
          <li
            v-for="b in user.bindings"
            :key="b.id"
            class="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border p-3"
            :class="b.inert ? 'border-warn' : 'border-border'"
            :data-testid="`binding-${b.id}`"
          >
            <div class="min-w-0 flex-1 basis-48">
              <p class="m-0 flex flex-wrap items-center gap-x-2 font-bold">
                <bdi>{{ bidiSafe(b.roleName) }}</bdi><ManagedBadge v-if="b.managed" :id="`managed-binding-${b.id}`" />
              </p>
              <p class="m-0 text-muted">{{ bidiSafe(where(b)) }}</p>
              <p v-if="b.inert" class="m-0 flex items-start gap-1 text-warn" role="note">
                <TriangleAlert :size="16" class="mt-1 flex-none" aria-hidden="true" />{{
                  t('user.inert', { what: isoList(b.unknown) })
                }}
              </p>
              <p v-else-if="b.scope.kind !== 'all' && canBind" class="m-0 text-muted">
                {{ t('scope.preview', { n: b.appliesTo }, b.appliesTo) }}
              </p>
              <p v-else-if="b.scope.kind === 'all'" class="m-0 text-muted">{{ t('scope.previewAll') }}</p>
              <p v-if="!b.inert && b.unknown.length" class="m-0 text-warn">
                {{ t('user.partlyInert', { what: isoList(b.unknown) }) }}
              </p>
            </div>
            <button
              v-if="canBind"
              type="button"
              class="btn btn-outline-danger"
              :aria-label="t('user.removeAccessFor', { role: b.roleName, where: where(b) })"
              :disabled="busy || b.managed"
              :aria-describedby="b.managed ? `managed-binding-${b.id}` : undefined"
              @click="removeBinding(b)"
            >
              <Trash2 :size="18" aria-hidden="true" />{{ t('user.removeAccess') }}
            </button>
          </li>
        </ul>
        <p v-if="!canBind" class="hint !mt-0">{{ t('user.needRbac') }}</p>
      </div>
    </div>

    <Dialog
      v-model="addOpen"
      :title="t('user.addAccessTitle', { name: user.username })"
      :description="t('user.addAccessDesc')"
    >
      <BindingForm
        :roles="roles"
        :targets="targets"
        id-prefix="ab"
        :submit-label="t('user.addAccess')"
        :busy="busy"
        @submit="addBinding"
      />
    </Dialog>
    <InviteLinkDialog
      v-if="link"
      v-model="linkOpen"
      :token="link.token"
      :expires-at="link.expiresAt"
      :username="user.username"
      :reset="user.status !== 'invited'"
    />
  </section>
  <div v-else-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
    <span class="flex-1">{{ loadError }}</span><RouterLink to="/users" class="btn no-underline">{{
      t('user.back')
    }}</RouterLink>
  </div>
  <div v-else class="skeleton h-40" aria-busy="true" />
</template>
