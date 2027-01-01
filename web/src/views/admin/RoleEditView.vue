<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { usePageTitle } from '../../lib/page'
import { reauthed } from '../../lib/adminReauth'
import { Globe, Link2, Lock } from 'lucide-vue-next'
import { api, type CatalogueEntry, type Role } from '../../api'
import { errorMessage } from '../../i18n'
import { groupCatalogue, lockedPerms, permKey, togglePerm } from '../../lib/rbacUi'
import { errorField } from '../../lib/rules'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { useToasts } from '../../stores/toast'
import { plainText } from '../../i18n/bidi'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const toasts = useToasts()
const catalogue = ref<CatalogueEntry[]>([])
const roles = ref<Role[]>([])
const name = ref('')
const perms = ref<string[]>([])
const requireTwoFactor = ref(false)
const loaded = ref(false)
const busy = ref(false)
const errors = ref<{ id: string; msg: string }[]>([])
const summary = ref<HTMLElement>()
const id = computed(() => String(route.params.id))
const isNew = computed(() => id.value === 'new')
const role = computed(() => roles.value.find((r) => r.id === id.value))
// templates open read-only; Super admin and the others can only be copied
const managed = computed(() => !isNew.value && !!role.value?.managed)
const readOnly = computed(() => !isNew.value && !!role.value && (!role.value.editable || managed.value))
const lockRef = computed(() => (managed.value ? `managed-role-${id.value}` : undefined))
const groups = computed(() => groupCatalogue(catalogue.value))
const locked = computed(() => lockedPerms(perms.value, catalogue.value))
const nameOf = (p: string) => p

onMounted(async () => {
  try {
    const r = await api.roles()
    catalogue.value = r.catalogue
    roles.value = r.roles
    const src = isNew.value ? r.roles.find((x) => x.id === route.query.from) : r.roles.find((x) => x.id === id.value)
    if (!isNew.value && !src) {
      await router.replace('/roles')
      return
    }
    perms.value = [...(src?.permissions ?? [])]
    requireTwoFactor.value = !!src?.requireTwoFactor && !isNew.value
    if (isNew.value) requireTwoFactor.value = !!src?.requireTwoFactor
    name.value = isNew.value ? (src ? plainText(t('roles.copyName', { name: src.name })) : '') : src!.name
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    loaded.value = true
  }
})

// a built-in role cannot be edited, but it can require two-factor login
async function saveFlag() {
  busy.value = true
  try {
    if (!(await reauthed(() => api.patchRole(id.value, { requireTwoFactor: requireTwoFactor.value })))) return
    toasts.ok(t('roles.saved'))
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
const tick = (p: string, on: boolean) => {
  perms.value = togglePerm(perms.value, p, on, catalogue.value)
}
async function save() {
  errors.value = []
  if (!name.value.trim()) errors.value.push({ id: 'role-name', msg: t('roles.errName') })
  if (errors.value.length) {
    await Promise.resolve()
    summary.value?.focus()
    return
  }
  busy.value = true
  try {
    const sent = await reauthed(() =>
      isNew.value
        ? api.createRole({
            name: name.value.trim(),
            permissions: perms.value,
            requireTwoFactor: requireTwoFactor.value,
          })
        : api.patchRole(id.value, {
            name: name.value.trim(),
            permissions: perms.value,
            requireTwoFactor: requireTwoFactor.value,
          }),
    )
    if (!sent) return // the check was cancelled: the form stays as it is
    toasts.ok(t('roles.saved'))
    await router.push('/roles')
  } catch (e) {
    const code = (e as { code?: string }).code
    errors.value = [
      { id: code === 'role_name_taken' || errorField(e) === 'name' ? 'role-name' : 'role-perms', msg: errorMessage(e) },
    ]
    await Promise.resolve()
    summary.value?.focus()
  } finally {
    busy.value = false
  }
}
const heading = computed(() =>
  readOnly.value
    ? t('roles.viewTitle', { name: name.value })
    : isNew.value
      ? t('roles.newTitle')
      : t('roles.editTitle', { name: role.value?.name ?? '' }),
)
usePageTitle(heading)
</script>

<template>
  <section v-if="loaded" class="mx-auto max-w-3xl">
    <RouterLink to="/roles" class="mb-2 hidden lg:inline-block">{{ t('roles.back') }}</RouterLink>
    <h1 class="mb-1 text-2xl font-extrabold max-lg:sr-only">{{ bidiSafe(heading) }}</h1>
    <p v-if="managed" class="mb-2 mt-0"><ManagedBadge :id="`managed-role-${id}`" /></p>
    <p v-if="readOnly" class="mb-4 mt-0 text-muted" role="note">
      {{
        managed
          ? t('managed.roleFixed')
          : role?.id === 'super_admin'
            ? t('roles.superAdminFixed')
            : t('roles.templateFixed')
      }}
    </p>
    <form class="flex flex-col gap-5" novalidate @submit.prevent="save">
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
      <div class="max-w-md">
        <label class="label" for="role-name">{{ t('roles.name') }}</label>
        <input
          id="role-name"
          v-model="name"
          class="input"
          type="text"
          maxlength="64"
          autocomplete="off"
          :readonly="readOnly"
          :aria-describedby="lockRef"
        />
      </div>

      <fieldset v-for="g in groups" :key="g.group" class="card m-0 min-w-0 p-4" :data-testid="`group-${g.group}`">
        <legend class="px-1 text-lg font-bold">{{ t(`perm.group_${g.group}`) }}</legend>
        <ul class="m-0 flex list-none flex-col gap-1 p-0">
          <li v-for="e in g.entries" :key="e.permission" class="rounded-lg">
            <label
              class="flex items-start gap-3 py-1.5"
              :class="readOnly || locked.has(e.permission) ? 'cursor-default' : 'cursor-pointer'"
            >
              <input
                type="checkbox"
                class="mt-0.5 h-[22px] w-[22px] flex-none accent-[var(--accent)]"
                :checked="perms.includes(e.permission)"
                :disabled="readOnly"
                :aria-disabled="locked.has(e.permission) || readOnly"
                :aria-describedby="`d-${permKey(e.permission)}${lockRef ? ' ' + lockRef : ''}`"
                :data-testid="`perm-${e.permission}`"
                @change="
                  (ev) => {
                    if (locked.has(e.permission)) {
                      ;(ev.target as HTMLInputElement).checked = true
                      return
                    }
                    tick(e.permission, (ev.target as HTMLInputElement).checked)
                  }
                "
              />
              <span class="min-w-0 flex-1">
                <span class="mono font-semibold">{{ bidiSafe(nameOf(e.permission)) }}</span>
                <span v-if="e.global" class="badge badge-accent ms-2 align-middle"
                  ><Globe :size="14" aria-hidden="true" />{{ t('perm.globalOnly') }}</span
                >
                <span :id="`d-${permKey(e.permission)}`" class="block text-muted">{{
                  t(`perm.${permKey(e.permission)}`)
                }}</span>
                <span v-if="e.requires" class="flex items-center gap-1 text-muted"
                  ><Link2 :size="14" aria-hidden="true" />{{ t('perm.needs', { perm: e.requires }) }}</span
                >
                <span v-if="locked.has(e.permission)" class="flex items-center gap-1 text-warn" role="note"
                  ><Lock :size="14" aria-hidden="true" />{{ t('perm.locked') }}</span
                >
              </span>
            </label>
          </li>
        </ul>
      </fieldset>
      <div class="card m-0 p-4" data-testid="role-2fa">
        <label class="flex items-start gap-3" :class="readOnly && !role ? 'cursor-default' : 'cursor-pointer'">
          <input
            v-model="requireTwoFactor"
            type="checkbox"
            class="mt-0.5 h-[22px] w-[22px] flex-none accent-[var(--accent)]"
            :disabled="managed"
            :aria-describedby="`role-2fa-hint${lockRef ? ' ' + lockRef : ''}`"
            data-testid="role-require-2fa"
          />
          <span class="min-w-0 flex-1"
            ><span class="font-semibold">{{ t('roles.requireTwoFactor') }}</span
            ><span id="role-2fa-hint" class="block text-muted">{{ t('roles.requireTwoFactorHint') }}</span></span
          >
        </label>
        <button
          v-if="readOnly"
          type="button"
          class="btn mt-3"
          :disabled="busy || managed || requireTwoFactor === !!role?.requireTwoFactor"
          :aria-describedby="lockRef"
          data-testid="role-save-2fa"
          @click="saveFlag"
        >
          {{ t('roles.save') }}
        </button>
      </div>
      <p id="role-perms" class="m-0 text-muted" role="status" aria-live="polite">
        {{ t('roles.permCount', { n: perms.length }, perms.length) }}. {{ t('perm.globalHint') }}
      </p>

      <div class="flex flex-wrap gap-2">
        <button v-if="!readOnly" type="submit" class="btn btn-primary" :disabled="busy" data-testid="role-save">
          {{ t('roles.save') }}
        </button>
        <RouterLink v-else :to="{ path: '/roles/new', query: { from: id } }" class="btn btn-primary no-underline">{{
          t('roles.copy')
        }}</RouterLink>
        <RouterLink to="/roles" class="btn no-underline">{{
          readOnly ? t('common.back') : t('common.cancel')
        }}</RouterLink>
      </div>
    </form>
  </section>
  <div v-else class="skeleton h-40" aria-busy="true" />
</template>
