<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, onMounted, ref, watch } from 'vue'
import ManagedBadge from '../../components/ManagedBadge.vue'
import { RouterLink, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import { useWide } from '../../lib/useMedia'
import { reauthed } from '../../lib/adminReauth'
import { Plus, Trash2 } from 'lucide-vue-next'
import { api, type GroupBindingsAnswer, type Scope } from '../../api'
import { errorMessage } from '../../i18n'
import { scopeText, useAccessData } from '../../lib/useAdminData'
import { composeSubject, describeSubject, type SubjectProblem } from '../../lib/groupSubject'
import { useAuth } from '../../stores/auth'
import BindingForm from '../../components/BindingForm.vue'
import Dialog from '../../components/Dialog.vue'
import { confirm } from '../../components/confirm'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const wide = useWide()
const toasts = useToasts()
const route = useRoute()
const auth = useAuth()
const { roles, targets, load: loadAccess } = useAccessData()
const data = ref<GroupBindingsAnswer | null>(null)
const loadError = ref('')
const open = ref(false)
const busy = ref(false)
const error = ref('')
const tried = ref(false)
// the form: where the group comes from ('known' or a provider id), then what names it
const KNOWN = '@known'
const source = ref('')
const knownPick = ref('')
const role = ref('')
const everyone = ref(false)
const group = ref('')
const roleTouched = ref(false)

const providers = computed(() => data.value?.providers ?? [])
const known = computed(() => data.value?.known ?? [])
const provider = computed(() => providers.value.find((p) => p.id === source.value))
const canOpenProviders = computed(() => auth.canGlobal('auth.manage'))
const result = computed(() =>
  source.value === KNOWN
    ? knownPick.value
      ? { ok: true as const, subject: knownPick.value }
      : { ok: false as const, problem: 'pick' as const }
    : composeSubject(provider.value, { role: role.value, everyone: everyone.value, group: group.value }),
)

const PROBLEM: Record<SubjectProblem | 'pick', string> = {
  pick: 'groups.pPick',
  empty: '',
  role_name: 'groups.pRoleName',
  role_length: 'groups.pRoleLength',
  group_padded: 'groups.pGroupPadded',
  group_long: 'groups.pGroupLong',
  no_guild: 'groups.pNoGuild',
}
// what is wrong with the role ID is said while typing; "empty" and "too short" wait until the field was left or Bind was pressed
const roleProblem = computed(() => {
  const r = result.value
  if (r.ok || provider.value?.kind !== 'discord' || everyone.value) return ''
  if (r.problem === 'role_name') return t(PROBLEM.role_name)
  if (r.problem === 'no_guild') return t(PROBLEM.no_guild)
  if (!(tried.value || roleTouched.value)) return ''
  return r.problem === 'empty' ? t('groups.pRoleEmpty') : r.problem === 'role_length' ? t(PROBLEM.role_length) : ''
})
const groupProblem = computed(() => {
  const r = result.value
  if (r.ok || provider.value?.kind !== 'oidc') return ''
  if (r.problem === 'empty') return tried.value ? t('groups.pGroupEmpty') : ''
  return t(PROBLEM[r.problem])
})
const pickProblem = computed(() => (source.value === KNOWN && !knownPick.value && tried.value ? t('groups.pPick') : ''))

function reset(subject = '') {
  error.value = ''
  tried.value = false
  roleTouched.value = false
  knownPick.value = ''
  role.value = ''
  everyone.value = false
  group.value = ''
  source.value = known.value.length ? KNOWN : (providers.value[0]?.id ?? '')
  // from a test login: the group the admin just received, ready to bind
  const d = /^discord:(\d+):(\d+)$/.exec(subject),
    g = /^group:([^:]+):(.+)$/s.exec(subject)
  if (d) {
    const p = providers.value.find((x) => x.kind === 'discord' && x.guildId === d[1])
    if (p) {
      source.value = p.id
      everyone.value = d[1] === d[2]
      role.value = everyone.value ? '' : d[2]
    }
  } else if (g && providers.value.some((x) => x.id === g[1])) {
    source.value = g[1]
    group.value = g[2]
  }
}
function openForm(subject = '') {
  reset(subject)
  open.value = true
}
watch(source, () => {
  error.value = ''
  tried.value = false
})

async function load() {
  loadError.value = ''
  try {
    data.value = await api.groupBindings()
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(async () => {
  await load()
  try {
    await loadAccess()
  } catch {
    /* the dialog then has no roles */
  }
  if (typeof route.query.subject === 'string' && route.query.subject) openForm(route.query.subject)
})

// a role with every permission of Super admin cannot be bound to a group (the server refuses it too)
const bindable = computed(() => {
  const every = roles.value.find((r) => r.id === 'super_admin')?.permissions ?? []
  return roles.value.filter(
    (r) => r.id !== 'super_admin' && !(every.length && every.every((p) => r.permissions.includes(p))),
  )
})
const serverName = (id: string) => targets.value.servers.find((s) => s.id === id)?.name ?? id
const where = (sc: Scope) => scopeText(sc, serverName, t('scope.kind_all'), (k) => t(`scope.kind_${k}`))
// provider name, then the group or the role id: the readable form of a stored subject
function readable(subject: string) {
  const v = describeSubject(subject, providers.value)
  return {
    provider: v.providerName,
    label: v.kind === 'discord-all' ? t('groups.everyMember') : v.label,
    id: v.kind === 'discord-role',
  }
}

async function add(b: { roleId: string; scope: Scope }) {
  error.value = ''
  tried.value = true
  const r = result.value
  if (!r.ok) return
  busy.value = true
  try {
    if (!(await reauthed(() => api.addGroupBinding({ subject: r.subject, ...b })))) return
    open.value = false
    toasts.ok(t('groups.added'))
    await load()
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
async function remove(id: number, subj: string) {
  const v = readable(subj)
  if (
    !(await confirm({
      title: t('groups.removeTitle', { subject: `${v.provider} · ${v.label}` }),
      body: t('groups.removeBody'),
      confirmLabel: t('groups.remove'),
      danger: true,
    }))
  )
    return
  try {
    await api.removeBinding(id)
    toasts.ok(t('groups.removed'))
  } catch (e) {
    toasts.error(errorMessage(e))
  }
  await load()
}
</script>

<template>
  <section>
    <PageHeader
      :title="t('groups.title')"
      :intro="t('groups.intro')"
      :action="t('groups.add')"
      :icon="Plus"
      testid="group-add"
      @action="openForm()"
    />
    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
      <span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">
        {{ t('common.retry') }}
      </button>
    </div>
    <div v-else-if="!data" class="flex flex-col gap-2" aria-busy="true">
      <div v-for="i in 3" :key="i" class="skeleton h-16" />
    </div>
    <p v-else-if="!data.bindings.length" class="card m-0 p-4 text-muted" role="status">{{ t('groups.empty') }}</p>
    <ul v-else-if="!wide" class="list" data-testid="group-list">
      <li v-for="b in data.bindings" :key="b.id" class="flex min-h-[54px] items-center gap-2 py-1.5 ps-3.5 pe-1.5">
        <span class="min-w-0 flex-1">
          <span class="block break-words font-semibold"
            ><bdi>{{ bidiSafe(readable(b.subject).provider) }}</bdi> ·
            <span :class="{ mono: readable(b.subject).id }" dir="auto">{{
              bidiSafe(readable(b.subject).label)
            }}</span></span
          >
          <span class="row-sub block"
            ><bdi>{{ bidiSafe(b.roleName) }}</bdi> · {{ bidiSafe(where(b.scope)) }}</span
          >
          <span class="row-sub mono block break-all text-[12px]" data-testid="group-raw">{{ b.subject }}</span>
        </span>
        <ManagedBadge v-if="b.managed" :id="`managed-binding-${b.id}`" compact class="me-2 flex-none" />
        <button
          v-if="!b.managed"
          type="button"
          class="btn btn-ghost btn-icon flex-none text-muted"
          :aria-label="t('groups.remove')"
          @click="remove(b.id, b.subject)"
        >
          <Trash2 :size="18" aria-hidden="true" />
        </button>
      </li>
    </ul>
    <ul v-else class="m-0 flex list-none flex-col gap-2 p-0" data-testid="group-list">
      <li v-for="b in data.bindings" :key="b.id" class="card flex flex-wrap items-center gap-x-4 gap-y-2 p-3">
        <div class="min-w-0 flex-1 basis-56">
          <p class="m-0 flex flex-wrap items-center gap-x-2 font-bold">
            <span class="break-words"
              ><bdi>{{ bidiSafe(readable(b.subject).provider) }}</bdi> ·
              <span :class="{ mono: readable(b.subject).id }" dir="auto">{{
                bidiSafe(readable(b.subject).label)
              }}</span></span
            ><ManagedBadge v-if="b.managed" :id="`managed-binding-${b.id}`" />
          </p>
          <p class="m-0 text-muted">
            <bdi>{{ bidiSafe(b.roleName) }}</bdi> · {{ bidiSafe(where(b.scope)) }}
          </p>
          <p class="mono m-0 break-all text-[12px] text-muted" data-testid="group-raw">{{ b.subject }}</p>
        </div>
        <button
          type="button"
          class="btn btn-icon"
          :aria-label="t('groups.remove')"
          :disabled="b.managed"
          :aria-describedby="b.managed ? `managed-binding-${b.id}` : undefined"
          @click="remove(b.id, b.subject)"
        >
          <Trash2 :size="18" aria-hidden="true" />
        </button>
      </li>
    </ul>

    <Dialog
      v-model="open"
      :title="t('groups.add')"
      :description="providers.length ? t('groups.formHint') : undefined"
      wide
    >
      <div v-if="!providers.length" class="flex flex-col gap-3" data-testid="group-no-providers">
        <p class="m-0">{{ t('groups.noProviders') }}</p>
        <RouterLink v-if="canOpenProviders" to="/providers" class="btn self-start">{{
          t('groups.openProviders')
        }}</RouterLink>
        <p v-else class="m-0 text-muted">{{ t('groups.noProvidersAsk') }}</p>
      </div>
      <div v-else class="flex flex-col gap-4">
        <p v-if="error" class="field-error !mt-0" role="alert">{{ error }}</p>
        <div>
          <label class="label" for="g-source">{{ t('groups.source') }}</label>
          <select id="g-source" v-model="source" class="input" data-testid="group-source">
            <option v-if="known.length" :value="KNOWN">{{ t('groups.sourceKnown') }}</option>
            <option v-for="p in providers" :key="p.id" :value="p.id">{{ bidiSafe(p.name) }}</option>
          </select>
        </div>
        <div v-if="source === KNOWN">
          <label class="label" for="g-known">{{ t('groups.known') }}</label>
          <select
            id="g-known"
            v-model="knownPick"
            class="input"
            :aria-invalid="!!pickProblem"
            data-testid="group-known"
          >
            <option value="">–</option>
            <option v-for="k in known" :key="k.subject" :value="k.subject">
              {{ bidiSafe(readable(k.subject).provider) }} · {{ bidiSafe(readable(k.subject).label) }} ({{
                t('groups.holders', { n: k.holders })
              }})
            </option>
          </select>
          <p v-if="pickProblem" class="field-error" role="alert">{{ pickProblem }}</p>
        </div>
        <template v-else-if="provider?.kind === 'discord'">
          <div>
            <span id="g-guild-l" class="label">{{ t('groups.guildId') }}</span>
            <p
              class="mono m-0 break-all rounded-lg border border-border bg-surface px-3 py-2"
              aria-labelledby="g-guild-l"
              data-testid="group-guild"
            >
              {{ provider.guildId }}
            </p>
            <p class="hint">{{ t('groups.guildHint') }}</p>
          </div>
          <label class="check"
            ><input v-model="everyone" type="checkbox" data-testid="group-everyone" />{{ t('groups.everyone') }}</label
          >
          <div v-if="!everyone">
            <label class="label" for="g-role">{{ t('groups.roleId') }}</label>
            <input
              id="g-role"
              v-model="role"
              class="input mono"
              type="text"
              inputmode="numeric"
              autocomplete="off"
              autocapitalize="off"
              spellcheck="false"
              maxlength="64"
              :aria-invalid="!!roleProblem"
              aria-describedby="g-role-hint"
              data-testid="group-role"
              @blur="roleTouched = true"
            />
            <p v-if="roleProblem" id="g-role-hint" class="field-error" role="alert" data-testid="group-role-error">
              {{ roleProblem }}
            </p>
            <p v-else id="g-role-hint" class="hint">{{ t('groups.roleHint') }}</p>
          </div>
        </template>
        <div v-else-if="provider">
          <label class="label" for="g-group">{{ t('groups.groupName') }}</label>
          <input
            id="g-group"
            v-model="group"
            class="input"
            type="text"
            autocomplete="off"
            autocapitalize="off"
            spellcheck="false"
            :aria-invalid="!!groupProblem"
            aria-describedby="g-group-hint"
            data-testid="group-name"
          />
          <p v-if="groupProblem" id="g-group-hint" class="field-error" role="alert">{{ groupProblem }}</p>
          <p v-else id="g-group-hint" class="hint">{{ t('groups.groupHint') }}</p>
        </div>
        <div class="rounded-xl border border-border p-3">
          <BindingForm
            :roles="bindable"
            :targets="targets"
            id-prefix="gb"
            group-bound
            :submit-label="t('groups.bind')"
            :busy="busy"
            @submit="add"
          />
        </div>
      </div>
    </Dialog>
  </section>
</template>
