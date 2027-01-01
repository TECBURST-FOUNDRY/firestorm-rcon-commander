<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Download, Info, Play, RotateCw, Square, Timer, X } from 'lucide-vue-next'
import { errorMessage } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import { useServerPerms } from '../../lib/perms'
import { Refused } from '../../lib/playerActions'
import { crowdLines, endsGames, playersOn, type ServerRun } from '../../lib/serverActions'
import { runServer } from '../../lib/serverRun'
import { useToasts } from '../../stores/toast'
import { confirm } from '../../components/confirm'

const { t } = useI18n()
const ctx = useServer()
const perms = useServerPerms()
const toasts = useToasts()
const busy = ref(false)
const s = computed(() => ctx.summary.value)
const enabled = computed(() => s.value?.runtime === 'systemd')
// the update button only works with an update command
const canUpdate = computed(() => !!s.value?.updateCommandSet)

const crowd = computed(() =>
  crowdLines([s.value ?? undefined], true)
    .map((l) => t(l.key, { n: l.n }))
    .join(' '),
)

async function run(action: ServerRun, ask?: { title: string; body: string; label: string; danger?: boolean }) {
  const id = ctx.id.value
  // the question says who is on it now, and does not change while it is open
  const seen = endsGames(action) && s.value ? playersOn(s.value) : undefined
  if (ask && !(await confirm({ title: ask.title, body: ask.body, confirmLabel: ask.label, danger: ask.danger }))) return
  busy.value = true
  try {
    await runServer(action, id, { bulk: false, seen })
    toasts.ok(t(`service.done_${action}`))
    await ctx.reload()
  } catch (e) {
    toasts.error(
      e instanceof Refused ? e.message : errorMessage(e),
      (e as { params?: { output?: string } }).params?.output,
    )
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="grid gap-4 lg:grid-cols-2">
    <section v-if="!enabled && s" class="card flex items-start gap-3 p-5 lg:col-span-2">
      <Info :size="22" class="mt-0.5 flex-none text-info" aria-hidden="true" />
      <div>
        <h2 class="text-lg font-bold">{{ t('service.noRuntimeTitle') }}</h2>
        <p class="m-0 mt-1 text-muted">{{ t('service.noRuntime') }}</p>
      </div>
    </section>
    <template v-else-if="s">
      <section class="card p-4">
        <h2 class="mb-1 text-lg font-bold">{{ t('service.title') }}</h2>
        <p class="mb-3 mt-0 text-muted">
          {{ t('server.service') }}: <strong class="text-text">{{ t(`service.${s.service}`) }}</strong>
        </p>
        <div class="grid grid-cols-3 gap-2">
          <button
            v-if="perms.can('server.runtime')"
            type="button"
            class="btn"
            :disabled="busy || s.service === 'active'"
            @click="run('start')"
          >
            <Play :size="18" aria-hidden="true" />{{ t('service.start') }}
          </button>
          <button
            v-if="perms.can('server.runtime')"
            type="button"
            class="btn btn-outline-danger"
            :disabled="busy || s.service === 'inactive'"
            @click="run('stop', { title: t('service.stopTitle'), body: crowd, label: t('service.stop'), danger: true })"
          >
            <Square :size="18" aria-hidden="true" />{{ t('service.stop') }}
          </button>
          <button
            v-if="perms.can('server.runtime')"
            type="button"
            class="btn"
            :disabled="busy"
            @click="
              run('restart', {
                title: t('service.restartTitle'),
                body: crowd,
                label: t('service.restart'),
                danger: true,
              })
            "
          >
            <RotateCw :size="18" aria-hidden="true" />{{ t('service.restart') }}
          </button>
        </div>
      </section>
      <section class="card p-4">
        <h2 class="mb-1 text-lg font-bold">{{ t('service.whenEmpty') }}</h2>
        <p class="mb-3 mt-0 text-muted">{{ t('service.whenEmptyHint') }}</p>
        <div v-if="s.pending" class="flex items-center gap-2 rounded-xl bg-surface-2 p-2 ps-3">
          <Timer :size="18" class="flex-none text-info" aria-hidden="true" /><span class="flex-1">{{
            t(`pending.${s.pending.kind}Long`)
          }}</span>
          <button
            v-if="perms.can(s.pending.kind === 'update' ? 'server.update' : 'server.runtime')"
            type="button"
            class="btn btn-sm"
            :disabled="busy"
            @click="run('cancel_pending')"
          >
            <X :size="16" aria-hidden="true" />{{ t('service.cancel') }}
          </button>
        </div>
        <div v-else class="grid gap-2 sm:grid-cols-2">
          <button
            v-if="perms.can('server.runtime')"
            type="button"
            class="btn"
            :disabled="busy"
            @click="run('restart_when_empty')"
          >
            <RotateCw :size="18" aria-hidden="true" />{{ t('service.restartEmpty') }}
          </button>
          <button
            v-if="perms.can('server.update')"
            type="button"
            class="btn"
            :class="s.updateAvailable && canUpdate ? 'btn-primary' : ''"
            :disabled="busy || !canUpdate"
            :aria-describedby="canUpdate ? undefined : 'update-why'"
            @click="run('update_when_empty')"
          >
            <Download :size="18" aria-hidden="true" />{{ t('service.updateEmpty') }}
          </button>
          <p v-if="!canUpdate && perms.can('server.update')" id="update-why" class="hint m-0 sm:col-span-2">
            {{ t('service.updateNeedsCommand') }}
          </p>
        </div>
      </section>
    </template>
  </div>
</template>
