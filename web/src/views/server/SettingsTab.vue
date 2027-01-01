<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useWide } from '../../lib/useMedia'
import { ChevronDown, Radio, Trash2 } from 'lucide-vue-next'
import { api, type ServerSummary } from '../../api'
import { errorMessage } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import { useFleet } from '../../stores/fleet'
import { useToasts } from '../../stores/toast'
import { confirm } from '../../components/confirm'
import ServerForm from '../../components/ServerForm.vue'
import { useAuth } from '../../stores/auth'

const { t } = useI18n()
const wide = useWide()
const ctx = useServer()
const fleet = useFleet()
const toasts = useToasts()
const router = useRouter()
const auth = useAuth()

// Live values the game reports (ServerInfo + GameInfo). Read-only: changing them
// needs the server's own config and a restart.
const yesNo = (v?: string) => (v === undefined ? undefined : /^(true|1)$/i.test(v) ? t('common.yes') : t('common.no'))
const live = computed(() => {
  const d = ctx.detail.value
  if (!d || d.state !== 'online') return []
  const g = d.game ?? {},
    i = d.info ?? {}
  const timeLimit =
    g.TimeLimit === undefined
      ? undefined
      : +g.TimeLimit > 0
        ? t('settings.minutes', { n: g.TimeLimit })
        : t('settings.noLimit')
  const rows: [string, string | undefined][] = [
    ['serverName', d.serverName || i.Name],
    ['map', d.map || i.Level],
    ['version', d.versionName ? `${d.versionName} (${d.build ?? '–'})` : undefined],
    ['gamePort', i.Port],
    ['playerLimit', g.PlayerLimit],
    ['vehicleLimit', g.VehicleLimit],
    ['mineLimit', g.MineLimit],
    ['timeLimit', timeLimit],
    ['bots', yesNo(g.bBots)],
    ['crates', yesNo(g.bSpawnCrates)],
    ['passworded', yesNo(g.bPassworded)],
    ['competitive', yesNo(g.bIsCompetitive)],
    ['steamRequired', yesNo(g.bSteamRequired)],
    [
      'privateMessages',
      g.bAllowPrivateMessaging === undefined
        ? undefined
        : !/^true$/i.test(g.bAllowPrivateMessaging)
          ? t('common.no')
          : /^true$/i.test(g.bPrivateMessageTeamOnly ?? '')
            ? t('settings.teamOnly')
            : t('common.yes'),
    ],
  ]
  return rows.filter((r): r is [string, string] => r[1] !== undefined && r[1] !== '')
})

async function saved(s: ServerSummary, mark?: number) {
  fleet.upsert(s, mark)
  toasts.ok(t('settings.saved'))
  await ctx.reload()
}
async function remove() {
  const name = ctx.summary.value?.name ?? ''
  if (
    !(await confirm({
      title: t('settings.removeTitle', { name }),
      body: t('settings.removeBody'),
      confirmLabel: t('settings.remove'),
      danger: true,
    }))
  )
    return
  try {
    await api.deleteServer(ctx.id.value)
    fleet.remove(ctx.id.value)
    toasts.ok(t('settings.removed', { name }))
    await router.replace('/')
  } catch (e) {
    toasts.error(errorMessage(e))
  }
}
</script>

<template>
  <div class="grid max-w-3xl gap-4">
    <details v-if="!wide && live.length" class="list" data-testid="live-settings">
      <summary class="row [&::-webkit-details-marker]:hidden">
        <Radio :size="18" class="flex-none text-accent" aria-hidden="true" /><span class="row-title">{{
          t('settings.liveTitle')
        }}</span
        ><ChevronDown :size="18" class="fold row-end" aria-hidden="true" />
      </summary>
      <dl class="m-0 px-3.5 py-2">
        <div v-for="[k, v] in live" :key="k" class="flex min-w-0 items-baseline justify-between gap-3 py-1">
          <dt class="text-muted">{{ t(`settings.live_${k}`) }}</dt>
          <dd class="m-0 min-w-0 break-words text-end font-semibold">
            <bdi>{{ bidiSafe(v) }}</bdi>
          </dd>
        </div>
      </dl>
      <p class="row-sub m-0 px-3.5 py-2">{{ t('settings.liveHint') }}</p>
    </details>
    <section v-else class="card p-4 sm:p-5" aria-labelledby="live-settings">
      <h2 id="live-settings" class="mb-1 flex items-center gap-2 text-lg font-bold">
        <Radio :size="18" class="text-accent" aria-hidden="true" />{{ t('settings.liveTitle') }}
      </h2>
      <p class="mb-3 mt-0 text-muted">{{ t('settings.liveHint') }}</p>
      <div v-if="!ctx.detail.value" class="skeleton h-40" aria-busy="true" />
      <p v-else-if="!live.length" class="m-0 text-muted">{{ t('settings.liveOffline') }}</p>
      <dl v-else class="m-0 grid grid-cols-1 gap-x-6 gap-y-2 sm:grid-cols-2">
        <div
          v-for="[k, v] in live"
          :key="k"
          class="flex min-w-0 items-baseline justify-between gap-3 border-b border-border pb-2"
        >
          <dt class="text-muted">{{ t(`settings.live_${k}`) }}</dt>
          <dd class="m-0 min-w-0 break-words text-end font-semibold">
            <bdi>{{ bidiSafe(v) }}</bdi>
          </dd>
        </div>
      </dl>
    </section>
    <section class="card p-4 sm:p-5" aria-labelledby="panel-settings">
      <h2 id="panel-settings" class="mb-3 text-lg font-bold">{{ t('settings.panelTitle') }}</h2>
      <div v-if="!ctx.detail.value" class="skeleton h-64" aria-busy="true" />
      <ServerForm
        v-else
        :key="ctx.id.value"
        id="settings-form"
        mode="edit"
        :server-id="ctx.id.value"
        :initial="ctx.detail.value.config"
        :server-name="ctx.detail.value.serverName"
        :tags-managed="ctx.detail.value.tagsManaged"
        @saved="saved"
      >
        <template #default="{ busy }"
          ><button type="submit" class="btn btn-primary self-start" :disabled="busy">
            {{ t('settings.save') }}
          </button></template
        >
      </ServerForm>
    </section>
    <section v-if="auth.canGlobal('servers.delete')" class="card border-danger-text/40 p-4 sm:p-5">
      <h2 class="mb-1 text-lg font-bold text-danger-text">{{ t('settings.danger') }}</h2>
      <p class="mb-3 mt-0 text-muted">{{ t('settings.removeHint') }}</p>
      <button type="button" class="btn btn-outline-danger" @click="remove">
        <Trash2 :size="18" aria-hidden="true" />{{ t('settings.remove') }}
      </button>
    </section>
  </div>
</template>
