<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The accounts on the desktop. The API sends all of them, so searching and sorting cover the whole list. Everything that
// changes an account is on its own page; only "Grant access" to somebody who waits is done from here, as on the phone.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ShieldCheck, UserCheck, UserCog } from 'lucide-vue-next'
import type { AdminUser } from '../api'
import ListTable from './ListTable.vue'
import UserStatus from './UserStatus.vue'
import { USER_ORDER, USER_SORTS, filterUsers, userDir, userValue, type UserSort } from '../lib/adminLists'
import { sortAfterClick, sortRows, type Column, type MenuItem } from '../lib/dataTable'
import { fmtDateTime, fmtRelative } from '../lib/format'
import { useSearchText, type Entry } from '../lib/tableState'
import { fmtSort, KEY_FORMS, parseSort, useQueryWriter } from '../lib/urlState'
import { isoList } from '../i18n'

const props = defineProps<{
  users: AdminUser[] | null
  error: string
  accessOf: (u: AdminUser) => string[]
  canBind: boolean
}>()
const emit = defineEmits<{ grant: [AdminUser]; retry: [] }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const write = useQueryWriter()
const list = ref<{ refocus: () => void }>()
defineExpose({ refocus: () => list.value?.refocus() })

const { q, onInput } = useSearchText(write, { wait: 200, reset: {} })
const sort = computed(() => parseSort<UserSort>(route.query.sort, USER_SORTS) ?? USER_ORDER)
const setSort = (k: UserSort) => write({ sort: fmtSort(sortAfterClick(sort.value, k, userDir)) }, { push: true })
const entry = (of: AdminUser): Entry<AdminUser> => ({ id: of.id, joinedAt: of.createdAt, of })
const known = computed(() => (props.users ?? []).map(entry))
const entries = computed(
  () =>
    props.users &&
    sortRows(
      filterUsers(props.users, q.value),
      (u) => userValue(u, sort.value.key),
      sort.value.dir,
      (u) => u.username,
    ).map(entry),
)
const columns = computed<Column<UserSort | 'access' | 'twofactor'>[]>(() => [
  { key: 'name', label: t('users.displayName'), sortable: true, head: true },
  { key: 'username', label: t('users.username'), sortable: true, from: 600 },
  { key: 'status', label: t('fleet.colStatus'), sortable: true },
  { key: 'access', label: t('user.access') },
  { key: 'login', label: t('users.colLogin'), sortable: true, from: 760 },
  { key: 'twofactor', label: t('user.twoFactor'), from: 1000 },
  { key: 'created', label: t('bans.created'), sortable: true, from: 1160 },
])
const page = (u: AdminUser) => `/users/${encodeURIComponent(u.id)}`
const grants = (u: AdminUser) => u.status === 'waiting' && props.canBind
const twoFactor = (u: AdminUser) =>
  u.provider !== 'local'
    ? '–'
    : u.twoFactor
      ? t('user.twoFactorOn')
      : u.twoFactorRequired
        ? t('user.twoFactorPending')
        : t('user.twoFactorOff')
const menu = (u: AdminUser): MenuItem[] => [
  { key: 'page', label: t('users.open'), icon: UserCog, run: () => void router.push(page(u)) },
  ...(grants(u)
    ? [{ key: 'grant', label: t('users.grantAccess'), icon: ShieldCheck, run: () => emit('grant', u) }]
    : []),
  ...(props.canBind
    ? [
        {
          key: 'check',
          label: t('user.checkAccess'),
          icon: UserCheck,
          run: () => void router.push({ path: '/access', query: { user: u.id } }),
        },
      ]
    : []),
]
</script>

<template>
  <ListTable
    id="users"
    ref="list"
    v-model:q="q"
    :label="t('users.title')"
    :search-label="t('users.search')"
    :entries="entries"
    :known="known"
    :name-of="(u: AdminUser) => u.displayName"
    :columns="columns"
    :sort="sort"
    :menu="menu"
    :empty="t('users.empty')"
    :error="error"
    :stale="!!error"
    scope="@users"
    :form="KEY_FORMS.user"
    :write="write"
    @search="onInput"
    @sort="
      (k) => {
        if (k !== 'access' && k !== 'twofactor') setSort(k)
      }
    "
    @retry="emit('retry')"
  >
    <template #cell="{ row: u, col }">
      <RouterLink
        v-if="col === 'name'"
        :to="page(u)"
        tabindex="-1"
        class="inline-block max-w-[260px] truncate align-middle font-semibold text-text no-underline hover:underline"
        @click.stop
        dir="auto"
        >{{ bidiSafe(u.displayName) }}</RouterLink
      >
      <span v-else-if="col === 'username'" class="mono block max-w-[220px] truncate">{{ bidiSafe(u.username) }}</span>
      <UserStatus v-else-if="col === 'status'" :status="u.status" />
      <span
        v-else-if="col === 'access'"
        class="block max-w-[clamp(180px,24vw,560px)] truncate"
        :class="accessOf(u).length ? '' : 'text-warn'"
        dir="auto"
        >{{ isoList(accessOf(u)) || t('users.noAccess') }}</span
      >
      <template v-else-if="col === 'login'">{{
        u.lastLoginAt ? fmtRelative(u.lastLoginAt) : t('users.neverLoggedIn')
      }}</template>
      <template v-else-if="col === 'twofactor'">{{ twoFactor(u) }}</template>
      <template v-else>{{ fmtDateTime(u.createdAt) }}</template>
    </template>
    <template v-if="canBind" #action="{ row: u }"
      ><button
        v-if="grants(u)"
        type="button"
        tabindex="-1"
        class="ctl"
        :data-testid="`grant-${u.username}`"
        @click="emit('grant', u)"
      >
        {{ t('users.grantAccess') }}
      </button></template
    >
    <template #pane="{ row: u }">
      <p class="m-0 flex flex-wrap items-center gap-[8px]">
        <UserStatus :status="u.status" /><span class="mono text-muted [overflow-wrap:anywhere]">{{
          bidiSafe(u.username)
        }}</span>
      </p>
      <div class="flex flex-wrap gap-[8px]">
        <RouterLink :to="page(u)" class="ctl" data-testid="pane-page"
          ><UserCog :size="16" aria-hidden="true" />{{ t('users.open') }}</RouterLink
        >
        <button v-if="grants(u)" type="button" class="ctl" @click="emit('grant', u)">
          <ShieldCheck :size="16" aria-hidden="true" />{{ t('users.grantAccess') }}
        </button>
        <RouterLink v-if="canBind" :to="{ path: '/access', query: { user: u.id } }" class="ctl"
          ><UserCheck :size="16" aria-hidden="true" />{{ t('user.checkAccess') }}</RouterLink
        >
      </div>
      <dl class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[4px]">
        <dt class="text-muted">{{ t('users.colLogin') }}</dt>
        <dd class="m-0">{{ u.lastLoginAt ? fmtDateTime(u.lastLoginAt) : t('users.neverLoggedIn') }}</dd>
        <dt class="text-muted">{{ t('bans.created') }}</dt>
        <dd class="m-0">{{ fmtDateTime(u.createdAt) }}</dd>
        <dt class="text-muted">{{ t('user.twoFactor') }}</dt>
        <dd class="m-0">{{ twoFactor(u) }}</dd>
      </dl>
      <p v-if="u.pendingInvite" class="m-0">
        {{ t('users.inviteUntil', { when: fmtDateTime(u.pendingInvite.expiresAt) }) }}
      </p>
      <section>
        <h3 class="mb-[6px] text-[14px] font-semibold text-muted">{{ t('user.access') }}</h3>
        <ul v-if="accessOf(u).length" class="m-0 flex list-none flex-wrap gap-[4px] p-0">
          <li v-for="s in accessOf(u)" :key="s" class="badge [overflow-wrap:anywhere]" dir="auto">{{ bidiSafe(s) }}</li>
        </ul>
        <p v-else class="m-0 text-warn">{{ t('users.noAccess') }}</p>
      </section>
    </template>
  </ListTable>
</template>
