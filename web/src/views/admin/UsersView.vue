<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import SearchField from '../../components/SearchField.vue'
import { useWide } from '../../lib/useMedia'
import { reauthed } from '../../lib/adminReauth'
import { ChevronRight, Plus, Search, UserPlus, X } from 'lucide-vue-next'
import { api, type AdminUser, type InviteResult, type Scope } from '../../api'
import { errorMessage, grantErrorMessage } from '../../i18n'
import { fmtDateTime, fmtRelative } from '../../lib/format'
import { scopeText, useAccessData } from '../../lib/useAdminData'
import { validUsername } from '../../lib/rbacUi'
import { errorField } from '../../lib/rules'
import BindingForm from '../../components/BindingForm.vue'
import Dialog from '../../components/Dialog.vue'
import InviteLinkDialog from '../../components/InviteLinkDialog.vue'
import UserStatus from '../../components/UserStatus.vue'
import { useAuth } from '../../stores/auth'

const { t } = useI18n()
const wide = useWide()
const { roles, targets, canBind, load: loadAccess } = useAccessData()
const users = ref<AdminUser[] | null>(null)
const loadError = ref('')
const q = ref('')
const open = ref(false)
const busy = ref(false)
const username = ref(''), displayName = ref('')
const staged = ref<{ roleId: string; scope: Scope }[]>([])
const errors = ref<{ id: string; msg: string }[]>([])
const summary = ref<HTMLElement>()
const link = ref<{ token: string; expiresAt: string; username: string } | null>(null)
const linkOpen = ref(false)

async function load() {
  loadError.value = ''
  try { users.value = await api.users() } catch (e) { loadError.value = errorMessage(e) }
}
onMounted(async () => { await load(); try { await loadAccess() } catch { /* the dialog then offers no access */ } })

const shown = computed(() => {
  const f = q.value.trim().toLowerCase()
  return (users.value ?? []).filter((u) => !f || u.username.toLowerCase().includes(f) || u.displayName.toLowerCase().includes(f))
})
const serverName = (id: string) => targets.value.servers.find((s) => s.id === id)?.name ?? id
const summaryOf = (u: AdminUser) => u.bindings.map((b) => `${b.roleName}${b.scope.kind === 'all' ? '' : ` (${scopeText(b.scope, serverName, '', (k) => t(`scope.kind_${k}`))})`}`)
const roleName = (id: string) => roles.value.find((r) => r.id === id)?.name ?? id

function openDialog() {
  username.value = ''; displayName.value = ''; staged.value = []; errors.value = []; open.value = true
}
const auth = useAuth()
const grantTo = ref<AdminUser | null>(null)
const grantOpen = ref(false)
async function grant(b: { roleId: string; scope: Scope }) {
  busy.value = true
  try { if (!(await reauthed(() => api.addBinding(grantTo.value!.id, b)))) return; grantOpen.value = false; await load() } catch (e) { loadError.value = grantErrorMessage(e, auth.me?.provider !== 'local'); grantOpen.value = false } finally { busy.value = false }
}
async function create() {
  errors.value = []
  if (!username.value.trim()) errors.value.push({ id: 'nu-name', msg: t('users.errUsername') })
  else if (!validUsername(username.value.trim())) errors.value.push({ id: 'nu-name', msg: t('users.errUsernameForm') })
  if (errors.value.length) { await Promise.resolve(); summary.value?.focus(); return }
  busy.value = true
  try {
    const made = await reauthed(() => api.createUser({ username: username.value.trim(), displayName: displayName.value.trim() || undefined, bindings: staged.value }))
    if (!made) return // the check was cancelled: the form stays as it is
    const r = made.value
    open.value = false
    link.value = { token: (r.invite as InviteResult).token, expiresAt: r.invite.expiresAt, username: r.user.username }
    linkOpen.value = true
    await load()
  } catch (e) {
    errors.value = [{ id: errorField(e) === 'username' || (e as { code?: string }).code === 'user_taken' ? 'nu-name' : 'nu-name', msg: errorMessage(e) }]
    await Promise.resolve(); summary.value?.focus()
  } finally { busy.value = false }
}
</script>

<template>
  <section>
    <PageHeader :title="t('users.title')" :intro="t('users.intro')" :action="t('users.invite')" :icon="UserPlus" testid="invite-open" @action="openDialog" />
    <div v-if="!wide" class="mb-2 flex"><SearchField id="user-search" v-model="q" :label="t('users.search')" /></div>
    <div v-else class="relative mb-4 max-w-md">
      <label class="sr-only" for="user-search">{{ t('users.search') }}</label>
      <Search :size="18" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden="true" />
      <input id="user-search" v-model="q" class="input !pl-10" type="search" :placeholder="t('users.search')" autocomplete="off" spellcheck="false" />
    </div>

    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert"><span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">{{ t('common.retry') }}</button></div>
    <div v-else-if="users === null" class="flex flex-col gap-2" aria-busy="true"><div v-for="i in 3" :key="i" class="skeleton h-20" /></div>
    <p v-else-if="!shown.length" class="card m-0 p-4 text-muted" role="status">{{ t('users.empty') }}</p>
    <ul v-else-if="!wide" class="list" data-testid="user-list">
      <li v-for="u in shown" :key="u.id" class="flex items-center" :data-testid="`user-${u.username}`">
        <RouterLink :to="`/users/${u.id}`" class="row row-2 min-w-0">
          <span class="min-w-0 flex-1"><span class="row-title block truncate">{{ u.displayName }}</span><span class="row-sub block truncate" :class="u.bindings.length || u.groups.length ? '' : '!text-warn'">{{ [...summaryOf(u), ...u.groups].join(', ') || t('users.noAccess') }}</span></span>
          <UserStatus v-if="u.status !== 'active'" :status="u.status" /><ChevronRight :size="18" class="flex-none text-muted" aria-hidden="true" />
        </RouterLink>
        <button v-if="u.status === 'waiting' && canBind" type="button" class="btn btn-primary btn-sm mr-2 flex-none" :data-testid="`grant-${u.username}`" @click="grantTo = u; grantOpen = true">{{ t('users.grantAccess') }}</button>
      </li>
    </ul>
    <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="user-list">
      <li v-for="u in shown" :key="u.id" class="card flex flex-wrap items-center gap-x-4 gap-y-2 p-3" :data-testid="`user-${u.username}`">
        <div class="min-w-0 flex-1 basis-56">
          <RouterLink :to="`/users/${u.id}`" class="font-bold">{{ u.displayName }}</RouterLink>
          <p class="m-0 mono text-muted">{{ u.username }}</p>
        </div>
        <UserStatus :status="u.status" />
        <div class="min-w-0 basis-56 text-muted">
          <p class="m-0">{{ u.lastLoginAt ? t('users.lastLogin', { when: fmtRelative(u.lastLoginAt) }) : t('users.neverLoggedIn') }}</p>
          <p v-if="u.pendingInvite" class="m-0">{{ t('users.inviteUntil', { when: fmtDateTime(u.pendingInvite.expiresAt) }) }}</p>
        </div>
        <ul class="m-0 flex min-w-0 basis-full list-none flex-wrap gap-1 p-0 sm:basis-auto">
          <li v-for="s in summaryOf(u)" :key="s" class="badge">{{ s }}</li>
          <li v-if="!u.bindings.length && !u.groups.length" class="badge badge-warn">{{ t('users.noAccess') }}</li>
          <li v-for="g in u.groups" :key="g" class="badge mono">{{ g }}</li>
        </ul>
        <button v-if="u.status === 'waiting' && canBind" type="button" class="btn btn-primary" :data-testid="`grant-${u.username}`" @click="grantTo = u; grantOpen = true">{{ t('users.grantAccess') }}</button>
      </li>
    </ul>

    <Dialog v-model="open" :title="t('users.inviteTitle')" :description="t('users.inviteDesc')" wide>
      <form class="flex flex-col gap-4" novalidate @submit.prevent="create">
        <div v-if="errors.length" ref="summary" tabindex="-1" role="alert" class="rounded-xl border border-danger-text p-3">
          <p class="m-0 font-bold text-danger-text">{{ t('common.fixErrors') }}</p>
          <ul class="m-0 mt-1 list-disc pl-5"><li v-for="e in errors" :key="e.id"><a :href="`#${e.id}`">{{ e.msg }}</a></li></ul>
        </div>
        <div>
          <label class="label" for="nu-name">{{ t('users.username') }}</label>
          <input id="nu-name" v-model="username" class="input" type="text" autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="32" />
          <p class="hint">{{ t('users.usernameHint') }}</p>
        </div>
        <div>
          <label class="label" for="nu-display">{{ t('users.displayName') }}</label>
          <input id="nu-display" v-model="displayName" class="input" type="text" autocomplete="off" maxlength="64" />
        </div>
        <template v-if="canBind">
          <div>
            <h3 class="m-0 text-base font-bold">{{ t('users.initialAccess') }}</h3>
            <p class="hint !mt-0">{{ t('users.initialAccessHint') }}</p>
            <ul v-if="staged.length" class="m-0 mt-2 flex list-none flex-wrap gap-2 p-0" data-testid="staged-bindings">
              <li v-for="(b, i) in staged" :key="i" class="badge !py-1">
                {{ roleName(b.roleId) }}{{ b.scope.kind === 'all' ? '' : ` (${scopeText(b.scope, serverName, '')})` }}
                <button type="button" class="btn btn-ghost btn-icon !min-h-0 !h-7 !w-7" :aria-label="t('users.unstage', { role: roleName(b.roleId) })" @click="staged.splice(i, 1)"><X :size="16" aria-hidden="true" /></button>
              </li>
            </ul>
          </div>
          <div class="rounded-xl border border-border p-3">
            <BindingForm :roles="roles" :targets="targets" id-prefix="nu-b" :submit-label="t('users.stage')" @submit="staged.push($event)" />
          </div>
        </template>
        <p v-else class="hint !mt-0">{{ t('users.noRbac') }}</p>
        <div class="flex flex-wrap justify-end gap-2">
          <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="busy" data-testid="invite-create"><Plus :size="18" aria-hidden="true" />{{ t('users.createInvite') }}</button>
        </div>
      </form>
    </Dialog>
    <Dialog v-model="grantOpen" :title="t('users.grantTitle', { name: grantTo?.displayName ?? '' })" :description="t('users.grantDesc')" wide>
      <BindingForm :roles="roles" :targets="targets" id-prefix="grant" :submit-label="t('users.grantAccess')" :busy="busy" @submit="grant" />
    </Dialog>
    <InviteLinkDialog v-if="link" v-model="linkOpen" :token="link.token" :expires-at="link.expiresAt" :username="link.username" />
  </section>
</template>
