<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// One binding: a role and where it applies. Used by the "add access" dialog and the invite dialog.
import { bidiSafe } from '../i18n/bidi'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccessTargets, Role, Scope } from '../api'
import { cleanScope, scopeValid } from '../lib/rbacUi'
import ScopePicker from './ScopePicker.vue'

const props = defineProps<{
  roles: Role[]
  targets: AccessTargets
  idPrefix: string
  submitLabel: string
  busy?: boolean
  groupBound?: boolean
}>()
const emit = defineEmits<{ submit: [{ roleId: string; scope: Scope }] }>()
const { t } = useI18n()
const roleId = ref(props.roles.find((r) => r.id === 'viewer')?.id ?? props.roles[0]?.id ?? '')
// the roles may arrive after the form opened: pick the default once they do
watch(
  () => props.roles,
  (rs) => {
    if (!roleId.value) roleId.value = rs.find((r) => r.id === 'viewer')?.id ?? rs[0]?.id ?? ''
  },
)
const scope = ref<Scope>({ kind: 'all' })
const tried = ref(false)
const allOnly = computed(() => roleId.value === 'super_admin') // Super admin only exists with scope all
watch(allOnly, (v) => {
  if (v) scope.value = { kind: 'all' }
})
const role = computed(() => props.roles.find((r) => r.id === roleId.value))
// a role bound to a group is held by whoever the provider puts in the group: say so when it can manage access
const POWER = ['rbac.manage', 'users.manage', 'auth.manage']
const power = computed(() => !!props.groupBound && !!role.value?.permissions.some((p) => POWER.includes(p)))
const ok = computed(() => !!role.value && scopeValid(scope.value))
function go() {
  tried.value = true
  if (ok.value) emit('submit', { roleId: roleId.value, scope: cleanScope(scope.value) })
}
</script>

<template>
  <form class="flex flex-col gap-4" novalidate @submit.prevent="go">
    <div>
      <label class="label" :for="`${idPrefix}-role`">{{ t('access.role') }}</label>
      <select :id="`${idPrefix}-role`" v-model="roleId" class="input" data-testid="binding-role">
        <option v-for="r in roles" :key="r.id" :value="r.id">
          {{ bidiSafe(r.name) }}{{ r.builtin ? ` (${t('roles.template')})` : '' }}
        </option>
      </select>
      <p v-if="role" class="hint">
        {{ t('roles.permCount', { n: role.permissions.length }, role.permissions.length) }}
      </p>
      <p v-if="power" class="field-error !mt-1" role="alert" data-testid="group-power-warning">
        {{ t('groups.warnPower') }}
      </p>
    </div>
    <ScopePicker v-model="scope" :targets="targets" :id-prefix="idPrefix" :all-only="allOnly" />
    <p v-if="tried && !scopeValid(scope)" class="field-error !mt-0" role="alert">{{ t('scope.needValue') }}</p>
    <button type="submit" class="btn btn-primary self-start" :disabled="busy" data-testid="binding-submit">
      {{ submitLabel }}
    </button>
  </form>
</template>
