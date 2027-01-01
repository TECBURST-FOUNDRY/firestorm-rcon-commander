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
import { CircleCheck, CircleX, UserCheck } from 'lucide-vue-next'
import { api, type AccessCheck, type AccessTargets, type CatalogueEntry } from '../../api'
import { errorMessage, iso } from '../../i18n'
import { groupCatalogue } from '../../lib/rbacUi'
import { scopeText } from '../../lib/useAdminData'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const targets = ref<AccessTargets>({ servers: [], tags: [], users: [] })
const catalogue = ref<CatalogueEntry[]>([])
const user = ref(String(route.query.user ?? ''))
const server = ref(String(route.query.server ?? ''))
const permission = ref(String(route.query.permission ?? ''))
const result = ref<{ user: string; server: string; checks: AccessCheck[] } | null>(null)
const error = ref('')
const busy = ref(false)
const resultEl = ref<HTMLElement>()
const groups = computed(() => groupCatalogue(catalogue.value))
const isGlobalPerm = computed(
  () => !!permission.value && !!catalogue.value.find((e) => e.permission === permission.value)?.global,
)
const serverName = (id: string) => targets.value.servers.find((s) => s.id === id)?.name ?? id
const needServer = computed(() => !isGlobalPerm.value)

onMounted(async () => {
  try {
    const [r, tg] = await Promise.all([api.roles(), api.accessTargets()])
    catalogue.value = r.catalogue
    targets.value = tg
    if (user.value && (server.value || isGlobalPerm.value)) await run()
  } catch (e) {
    error.value = errorMessage(e)
  }
})

async function run() {
  error.value = ''
  if (!user.value || (needServer.value && !server.value)) {
    error.value = t('access.errPick')
    return
  }
  busy.value = true
  try {
    result.value = await api.accessCheck({
      user: user.value,
      server: needServer.value ? server.value : undefined,
      permission: permission.value || undefined,
    })
    void router.replace({
      query: { user: user.value, server: server.value || undefined, permission: permission.value || undefined },
    })
    await Promise.resolve()
    resultEl.value?.focus()
  } catch (e) {
    error.value = errorMessage(e)
    result.value = null
  } finally {
    busy.value = false
  }
}
const single = computed(() => (result.value?.checks.length === 1 ? result.value.checks[0]! : null))
const why = (c: AccessCheck) => (c.reason ? t(`access.reason_${c.reason}`) : '')
</script>

<template>
  <section>
    <PageHeader :title="t('access.title')" :intro="t('access.intro')" />
    <form
      class="card mb-4 grid gap-3 p-3.5 sm:grid-cols-2 lg:gap-4 lg:p-4 lg:grid-cols-4"
      novalidate
      @submit.prevent="run"
    >
      <div>
        <label class="label" for="ac-user">{{ t('access.user') }}</label>
        <select id="ac-user" v-model="user" class="input" data-testid="check-user">
          <option value="" disabled>{{ t('access.pickUser') }}</option>
          <option v-for="u in targets.users" :key="u.id" :value="u.id">
            {{ bidiSafe(u.displayName) }} ({{ bidiSafe(u.username) }})
          </option>
        </select>
      </div>
      <div>
        <label class="label" for="ac-perm">{{ t('access.permission') }}</label>
        <select id="ac-perm" v-model="permission" class="input" data-testid="check-perm">
          <option value="">{{ t('access.allPermissions') }}</option>
          <optgroup v-for="g in groups" :key="g.group" :label="t(`perm.group_${g.group}`)">
            <option v-for="e in g.entries" :key="e.permission" :value="e.permission">{{ e.permission }}</option>
          </optgroup>
        </select>
      </div>
      <div>
        <label class="label" for="ac-server">{{ t('access.server') }}</label>
        <select id="ac-server" v-model="server" class="input" :disabled="isGlobalPerm" data-testid="check-server">
          <option value="" :disabled="needServer">
            {{ isGlobalPerm ? t('access.noServerNeeded') : t('access.pickServer') }}
          </option>
          <option v-for="s in targets.servers" :key="s.id" :value="s.id">{{ bidiSafe(s.name) }}</option>
        </select>
      </div>
      <div class="flex items-end">
        <button type="submit" class="btn btn-primary w-full" :disabled="busy" data-testid="check-run">
          <UserCheck :size="18" aria-hidden="true" />{{ t('access.check') }}
        </button>
      </div>
    </form>
    <p v-if="error" class="field-error" role="alert">{{ error }}</p>

    <div ref="resultEl" tabindex="-1" aria-live="polite" data-testid="check-result">
      <div v-if="single" class="card flex flex-col gap-2 p-4">
        <p
          class="m-0 flex items-center gap-2 text-lg font-bold"
          :class="single.allowed ? 'text-ok' : 'text-danger-text'"
        >
          <CircleCheck v-if="single.allowed" :size="22" aria-hidden="true" /><CircleX
            v-else
            :size="22"
            aria-hidden="true"
          />
          {{
            single.allowed
              ? t('access.allowed', { user: result!.user, perm: single.permission })
              : t('access.denied', { user: result!.user, perm: single.permission })
          }}
        </p>
        <p v-if="!single.allowed" class="m-0">{{ why(single) }}</p>
        <template v-else>
          <p class="m-0 font-semibold">{{ t('access.decidedBy') }}</p>
          <ul class="m-0 list-disc ps-5">
            <li v-for="v in single.via" :key="v.bindingId">
              {{ t('access.via', { role: v.roleName, where: scopeText(v.scope, serverName, t('scope.kind_all')) }) }}
            </li>
          </ul>
        </template>
      </div>
      <div v-else-if="result" class="card p-4">
        <h2 class="m-0 mb-2 text-lg font-bold">
          {{ t('access.matrixTitle', { user: result.user, server: result.server ? serverName(result.server) : '' }) }}
        </h2>
        <div
          class="scroll-x"
          style="scrollbar-width: auto"
          tabindex="0"
          role="region"
          :aria-label="
            t('access.matrixTitle', { user: result.user, server: result.server ? serverName(result.server) : '' })
          "
        >
          <table class="w-full min-w-[34rem] border-collapse" data-testid="matrix">
            <thead>
              <tr>
                <th scope="col" class="p-2 text-start">{{ t('access.permission') }}</th>
                <th scope="col" class="p-2 text-start">{{ t('access.result') }}</th>
                <th scope="col" class="p-2 text-start">{{ t('access.decidedBy') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="c in result.checks"
                :key="c.permission"
                class="border-t border-border"
                :data-testid="`row-${c.permission}`"
              >
                <th scope="row" class="mono p-2 text-start font-semibold">{{ c.permission }}</th>
                <td class="p-2">
                  <span
                    class="inline-flex items-center gap-1 font-semibold"
                    :class="c.allowed ? 'text-ok' : 'text-muted'"
                    ><CircleCheck v-if="c.allowed" :size="16" aria-hidden="true" /><CircleX
                      v-else
                      :size="16"
                      aria-hidden="true"
                    />{{ c.allowed ? t('access.yes') : t('access.no') }}</span
                  >
                </td>
                <td class="p-2 text-muted">
                  {{
                    c.allowed
                      ? c.via
                          .map((v) => `${iso(v.roleName)} (${scopeText(v.scope, serverName, t('scope.kind_all'))})`)
                          .join('; ')
                      : why(c)
                  }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </section>
</template>
