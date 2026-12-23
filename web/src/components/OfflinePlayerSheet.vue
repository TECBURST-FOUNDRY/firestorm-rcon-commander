<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// A name in the chat whose player is not on the server any more: ban from what the history knows, or open the history.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { Ban as BanIcon, Eraser, History } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import HistoryBanDialog from './HistoryBanDialog.vue'
import ErasePlayerDialog from './ErasePlayerDialog.vue'
import { useAuth, PERM } from '../stores/auth'
import { api, type Session } from '../api'
import { useServer } from '../lib/serverContext'
import { useServerPerms } from '../lib/perms'

const { t } = useI18n()
const router = useRouter()
const ctx = useServer()
const perms = useServerPerms()
const auth = useAuth()
const eraser = ref<InstanceType<typeof ErasePlayerDialog>>()
const target = ref<{ name: string; playerId: string } | null>(null)
const found = ref<Session | null>(null)
const loading = ref(false)
const failed = ref(false)
const ban = ref<InstanceType<typeof HistoryBanDialog>>()
const open = computed({ get: () => target.value !== null, set: (v) => { if (!v) target.value = null } })
let run = 0

async function show(name: string, playerId: string) {
  const mine = ++run
  target.value = { name, playerId }; found.value = null; failed.value = false; loading.value = true
  try {
    const r = await api.history(ctx.id.value, name, { limit: 50 })
    if (mine !== run) return
    // the session of this very visit if the id still fits, else the newest one under exactly this name
    const same = r.items.filter((s) => s.name === name)
    found.value = same.find((s) => s.playerId === playerId) ?? same[0] ?? null
  } catch { if (mine === run) failed.value = true } finally { if (mine === run) loading.value = false }
}
function doBan() {
  const s = found.value
  if (!s) return
  open.value = false
  ban.value?.show({ name: s.name, hwid: s.hwid, steamId: s.steamId, uuid: s.uuid, ip: s.ip, serverId: s.serverId, online: !s.leftAt, keys: s.keys, sessionId: s.id })
}
function doErase() {
  const sess = found.value
  if (!sess) return
  open.value = false
  eraser.value?.show({ sessionId: sess.id }, sess.name)
}
function toHistory() {
  const name = target.value?.name ?? ''
  open.value = false
  void router.push({ path: `/servers/${encodeURIComponent(ctx.id.value)}/history`, query: { q: name } })
}
defineExpose({ show })
</script>

<template>
  <Dialog v-model="open" :title="target?.name ?? ''">
    <div class="flex flex-col gap-3" data-testid="offline-sheet">
      <p class="m-0 font-semibold">{{ t('offline.title') }}</p>
      <p v-if="loading" class="m-0 text-muted" aria-busy="true">{{ t('offline.looking') }}</p>
      <p v-else-if="failed" class="field-error m-0" role="alert">{{ t('offline.failed') }}</p>
      <p v-else-if="!found" class="m-0 text-muted">{{ t('offline.noHistory') }}</p>
      <div class="grid gap-2 sm:grid-cols-2">
        <button v-if="perms.can('players.ban')" type="button" class="btn btn-outline-danger" :disabled="!found" data-testid="offline-ban" @click="doBan"><BanIcon :size="17" aria-hidden="true" />{{ t('players.ban') }}</button>
        <button v-if="perms.can('history.view')" type="button" class="btn" data-testid="offline-history" @click="toHistory"><History :size="17" aria-hidden="true" />{{ t('offline.showHistory') }}</button>
        <button v-if="auth.canGlobal(PERM.erase)" type="button" class="btn" :disabled="!found" data-testid="offline-erase" @click="doErase"><Eraser :size="17" aria-hidden="true" />{{ t('erase.button') }}</button>
      </div>
    </div>
  </Dialog>
  <HistoryBanDialog ref="ban" />
  <ErasePlayerDialog v-if="auth.canGlobal(PERM.erase)" ref="eraser" />
</template>
