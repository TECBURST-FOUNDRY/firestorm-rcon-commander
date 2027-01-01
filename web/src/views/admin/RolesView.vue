<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import { useWide } from '../../lib/useMedia'
import { reauthed } from '../../lib/adminReauth'
import { usePicked } from '../../lib/usePicked'
import { ChevronRight, Copy, Eye, MoreHorizontal, Pencil, Plus, Trash2 } from 'lucide-vue-next'
import { api, type Role } from '../../api'
import { errorMessage, iso } from '../../i18n'
import { scopeText } from '../../lib/useAdminData'
import Dialog from '../../components/Dialog.vue'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { confirm } from '../../components/confirm'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const wide = useWide()
const { item: picked, open: pickedOpen, then } = usePicked<Role>()
const toasts = useToasts()
const roles = ref<Role[] | null>(null)
const loadError = ref('')
const blocked = ref<Role | null>(null)
const blockedOpen = ref(false)

async function load() {
  loadError.value = ''
  try {
    roles.value = (await api.roles()).roles
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(load)

async function remove(r: Role) {
  if (
    !(await confirm({
      title: t('roles.deleteTitle', { name: r.name }),
      body: t('roles.deleteBody'),
      confirmLabel: t('roles.delete'),
      danger: true,
    }))
  )
    return
  try {
    if (!(await reauthed(() => api.deleteRole(r.id)))) return
    toasts.ok(t('roles.deleted'))
    await load()
  } catch (e) {
    if ((e as { code?: string }).code === 'role_in_use') {
      await load()
      blocked.value = roles.value?.find((x) => x.id === r.id) ?? r
      blockedOpen.value = true
    } else toasts.error(errorMessage(e))
  }
}
</script>

<template>
  <section>
    <PageHeader :title="t('roles.title')" :intro="t('roles.intro')">
      <template #actions
        ><RouterLink
          to="/roles/new"
          class="btn no-underline"
          :class="wide ? 'btn-primary' : 'btn-ghost btn-icon text-accent-text'"
          :aria-label="t('roles.new')"
          data-testid="role-new"
          ><Plus :size="wide ? 18 : 22" aria-hidden="true" /><span v-if="wide">{{ t('roles.new') }}</span></RouterLink
        ></template
      >
    </PageHeader>
    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
      <span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">
        {{ t('common.retry') }}
      </button>
    </div>
    <div v-else-if="!roles" class="flex flex-col gap-2" aria-busy="true">
      <div v-for="i in 4" :key="i" class="skeleton h-16" />
    </div>
    <template v-else-if="!wide">
      <h2 class="list-head">{{ t('roles.custom') }}</h2>
      <p v-if="!roles.some((x) => !x.builtin)" class="card m-0 mb-5 px-3.5 py-3 text-muted" role="status">
        {{ t('roles.noneCustom') }}
      </p>
      <ul v-else class="list mb-5" data-testid="custom-roles">
        <li
          v-for="r in roles.filter((x) => !x.builtin)"
          :key="r.id"
          class="flex items-center"
          :data-testid="`role-${r.id}`"
        >
          <RouterLink :to="`/roles/${r.id}`" class="row row-2 min-w-0 !pe-1"
            ><span class="min-w-0 flex-1"
              ><span class="row-title flex items-center gap-2"
                ><span class="truncate" dir="auto">{{ bidiSafe(r.name) }}</span
                ><ManagedBadge compact v-if="r.managed" :id="`managed-role-${r.id}`" /></span
              ><span class="row-sub line-clamp-2"
                >{{ t('roles.permCount', { n: r.permissions.length }, r.permissions.length) }} ·
                {{ t('roles.boundCount', { n: r.bindings.length }, r.bindings.length) }}</span
              ></span
            ></RouterLink
          >
          <button
            type="button"
            class="btn btn-ghost btn-icon me-1.5 flex-none text-muted"
            aria-haspopup="dialog"
            :aria-label="`${t('players.actions')}: ${iso(r.name)}`"
            @click="picked = r"
          >
            <MoreHorizontal :size="20" aria-hidden="true" />
          </button>
        </li>
      </ul>
      <h2 class="list-head">{{ t('roles.templates') }}</h2>
      <ul class="list">
        <li
          v-for="r in roles.filter((x) => x.builtin)"
          :key="r.id"
          class="flex items-center"
          :data-testid="`role-${r.id}`"
        >
          <RouterLink :to="`/roles/${r.id}`" class="row row-2 min-w-0 !pe-1"
            ><span class="min-w-0 flex-1"
              ><span class="row-title flex items-center gap-2"
                ><span class="truncate" dir="auto">{{ bidiSafe(r.name) }}</span></span
              ><span class="row-sub line-clamp-2"
                >{{ t(`roles.desc_${r.id}`) }} ·
                {{ t('roles.permCount', { n: r.permissions.length }, r.permissions.length) }}</span
              ></span
            ></RouterLink
          >
          <button
            type="button"
            class="btn btn-ghost btn-icon me-1.5 flex-none text-muted"
            aria-haspopup="dialog"
            :aria-label="`${t('players.actions')}: ${iso(r.name)}`"
            @click="picked = r"
          >
            <MoreHorizontal :size="20" aria-hidden="true" />
          </button>
        </li>
      </ul>
    </template>
    <template v-else>
      <h2 class="mb-2 text-lg font-bold">{{ t('roles.templates') }}</h2>
      <ul class="m-0 mb-6 flex list-none flex-col gap-2 p-0">
        <li
          v-for="r in roles.filter((x) => x.builtin)"
          :key="r.id"
          class="card flex flex-wrap items-center gap-x-4 gap-y-2 p-3"
          :data-testid="`role-${r.id}`"
        >
          <div class="min-w-0 flex-1 basis-56">
            <p class="m-0 font-bold">
              <bdi>{{ bidiSafe(r.name) }}</bdi> <span class="badge">{{ t('roles.template') }}</span>
            </p>
            <p class="m-0 text-muted">
              {{ t(`roles.desc_${r.id}`) }} ·
              {{ t('roles.permCount', { n: r.permissions.length }, r.permissions.length) }}
            </p>
          </div>
          <RouterLink
            :to="`/roles/${r.id}`"
            class="btn no-underline"
            :aria-label="t('roles.viewRole', { name: r.name })"
            ><Eye :size="18" aria-hidden="true" />{{ t('roles.view') }}</RouterLink
          >
          <RouterLink
            :to="{ path: '/roles/new', query: { from: r.id } }"
            class="btn no-underline"
            :aria-label="t('roles.copyRole', { name: r.name })"
            ><Copy :size="18" aria-hidden="true" />{{ t('roles.copy') }}</RouterLink
          >
        </li>
      </ul>
      <h2 class="mb-2 text-lg font-bold">{{ t('roles.custom') }}</h2>
      <p v-if="!roles.some((x) => !x.builtin)" class="card m-0 p-4 text-muted" role="status">
        {{ t('roles.noneCustom') }}
      </p>
      <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="custom-roles">
        <li
          v-for="r in roles.filter((x) => !x.builtin)"
          :key="r.id"
          class="card flex flex-wrap items-center gap-x-4 gap-y-2 p-3"
          :data-testid="`role-${r.id}`"
        >
          <div class="min-w-0 flex-1 basis-56">
            <p class="m-0 flex flex-wrap items-center gap-x-2 font-bold">
              <bdi>{{ bidiSafe(r.name) }}</bdi><ManagedBadge v-if="r.managed" :id="`managed-role-${r.id}`" />
            </p>
            <p class="m-0 text-muted">
              {{ t('roles.permCount', { n: r.permissions.length }, r.permissions.length) }} ·
              {{ t('roles.boundCount', { n: r.bindings.length }, r.bindings.length) }}
            </p>
          </div>
          <RouterLink
            :to="`/roles/${r.id}`"
            class="btn no-underline"
            :aria-label="t('roles.editRole', { name: r.name })"
            ><Pencil :size="18" aria-hidden="true" />{{ r.managed ? t('roles.view') : t('roles.edit') }}</RouterLink
          >
          <RouterLink
            :to="{ path: '/roles/new', query: { from: r.id } }"
            class="btn no-underline"
            :aria-label="t('roles.copyRole', { name: r.name })"
            ><Copy :size="18" aria-hidden="true" />{{ t('roles.copy') }}</RouterLink
          >
          <button
            type="button"
            class="btn btn-outline-danger"
            :aria-label="t('roles.deleteRole', { name: r.name })"
            :disabled="r.managed"
            :aria-describedby="r.managed ? `managed-role-${r.id}` : undefined"
            @click="remove(r)"
          >
            <Trash2 :size="18" aria-hidden="true" />{{ t('roles.delete') }}
          </button>
        </li>
      </ul>
    </template>

    <Dialog v-model="pickedOpen" :title="iso(picked?.name ?? '')">
      <p v-if="picked?.managed" class="mb-3 mt-0"><ManagedBadge id="managed-picked" /></p>
      <div v-if="picked" class="list">
        <RouterLink :to="`/roles/${picked.id}`" class="row"
          ><Eye
            v-if="picked.builtin || picked.managed"
            :size="20"
            class="flex-none text-muted"
            aria-hidden="true" /><Pencil v-else :size="20" class="flex-none text-muted" aria-hidden="true" /><span
            class="row-title"
            >{{ picked.builtin || picked.managed ? t('roles.view') : t('roles.edit') }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true"
        /></RouterLink>
        <RouterLink :to="{ path: '/roles/new', query: { from: picked.id } }" class="row"
          ><Copy :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('roles.copy')
          }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true"
        /></RouterLink>
        <button
          v-if="!picked.builtin"
          type="button"
          class="row row-danger"
          :disabled="picked.managed"
          :aria-describedby="picked.managed ? 'managed-picked' : undefined"
          @click="then(remove)"
        >
          <Trash2 :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
            t('roles.delete')
          }}</span>
        </button>
      </div>
    </Dialog>

    <Dialog
      v-model="blockedOpen"
      :title="t('roles.inUseTitle', { name: blocked?.name ?? '' })"
      :description="t('roles.inUseDesc')"
    >
      <ul class="m-0 flex list-none flex-col gap-1 p-0" data-testid="role-in-use">
        <li v-for="b in blocked?.bindings ?? []" :key="b.id" class="flex flex-wrap gap-x-2">
          <RouterLink :to="`/users/${b.userId}`" class="font-semibold" @click="blockedOpen = false"
            ><bdi>{{ bidiSafe(b.username) }}</bdi></RouterLink
          >
          <span class="text-muted">{{ scopeText(b.scope, (id) => id, t('scope.kind_all')) }}</span>
        </li>
      </ul>
      <template #footer
        ><button type="button" class="btn" @click="blockedOpen = false">{{ t('common.close') }}</button></template
      >
    </Dialog>
  </section>
</template>
