<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Ban someone who is no longer (or not only) on a server: from a history row or a found person.
// Always bans by session (POST /api/bans with sessionId): the server reads the identifiers from it,
// records its server as their source and resolves the alias sessions the same way. The values the
// admin sees only choose which kinds count.
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Ban as BanIcon } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import AnnounceField from './AnnounceField.vue'
import BanFields from './BanFields.vue'
import { api } from '../api'
import { errorMessage } from '../i18n'
import { gameReason } from '../lib/announce'
import { dropSecondClick, heldEnter } from '../lib/bulk'
import { canBanBy, defaultChosen, type KnownIds } from '../lib/banIds'
import { historyBanBody } from '../lib/historyBan'
import { MAX_ALIAS_SESSIONS } from '../lib/people'
import { useBanReach } from '../lib/banReach'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'
import type { BanReach, IdKeys } from '../api'

/**
 * Who to ban: the session names the person (and its server is the source of the identifiers), `aliasSessions`
 * the sessions of the same person with other identifiers. Without players.view_identifiers the values are
 * empty and `keys` tell which kinds are known.
 */
export interface BanTarget {
  name: string
  hwid: string
  steamId: string
  uuid: string
  ip: string
  serverId: string
  online: boolean
  keys?: IdKeys
  sessionId: number
  aliasSessions?: number[]
  aliasLeftOut?: number
}

const emit = defineEmits<{ banned: []; closed: [] }>()
const { t } = useI18n()
const br = useBanReach()
const auth = useAuth()
const toasts = useToasts()
const target = ref<BanTarget | null>(null)
const open = computed({
  get: () => target.value !== null,
  set: (v) => {
    if (!v) target.value = null
  },
})
const reason = ref('')
const busy = ref(false)
const announce = ref(true)
const canAnnounce = computed(() => auth.canAny('chat.send'))
const ban = reactive({
  duration: 10080,
  reach: 'all' as BanReach,
  tags: [] as string[],
  ids: defaultChosen({ hwid: '', steamId: '', uuid: '', ip: '' }),
})
const redacted = computed(
  () =>
    !!target.value &&
    !target.value.hwid &&
    !target.value.steamId &&
    !target.value.uuid &&
    !target.value.ip &&
    !!target.value.keys,
)
const known = computed<KnownIds>(() => ({
  hwid: target.value?.hwid || target.value?.keys?.hwid || '',
  steamId: target.value?.steamId || target.value?.keys?.steamId || '',
  uuid: target.value?.uuid || target.value?.keys?.uuid || '',
  ip: target.value?.ip || target.value?.keys?.ip || '',
}))
const scopeCount = computed(() => br.count(ban))
const canSubmit = computed(
  () => !busy.value && !!reason.value.trim() && canBanBy(ban.ids, known.value) && br.valid(ban),
)

function show(p: BanTarget) {
  target.value = p
  reason.value = ''
  announce.value = true
  Object.assign(ban, {
    duration: 10080,
    reach: br.defaultChoice().reach,
    tags: br.defaultChoice().tags,
    ids: defaultChosen({
      hwid: p.hwid || p.keys?.hwid || '',
      steamId: p.steamId || p.keys?.steamId || '',
      uuid: p.uuid || p.keys?.uuid || '',
      ip: p.ip || p.keys?.ip || '',
    }),
  })
}
async function submit() {
  const p = target.value
  if (!p || !canSubmit.value) return
  busy.value = true
  try {
    const common = {
      name: p.name,
      reason: gameReason(reason.value, t),
      ...br.fields(ban, p.serverId),
      durationMinutes: ban.duration || undefined,
      announce: (canAnnounce.value && announce.value) || undefined,
    }
    await api.createBan(historyBanBody(p, common, ban.ids, known.value))
    const key = p.online
      ? scopeCount.value > 1
        ? 'history.banned_online_all'
        : 'history.banned_online'
      : scopeCount.value > 1
        ? 'history.banned_all'
        : 'history.banned'
    toasts.ok(
      ban.reach === 'all' && !p.online
        ? t('reach.bannedAll', { name: p.name, n: scopeCount.value })
        : t(key, { name: p.name, n: scopeCount.value }),
    )
    target.value = null
    emit('banned')
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
defineExpose({ show })
</script>

<template>
  <Dialog
    v-model="open"
    ban
    :title="t('players.banTitle', { name: target?.name ?? '' })"
    @closed="emit('closed')"
    @keydown.capture="heldEnter($event) && $event.preventDefault()"
    @click.capture="dropSecondClick"
  >
    <form id="hist-ban-form" class="flex flex-col gap-4" @submit.prevent="submit">
      <p v-if="target?.aliasLeftOut" class="m-0 text-sm text-warn" role="status" data-test="alias-left-out">
        {{ t('history.banAliasesLeftOut', { n: target.aliasLeftOut, max: MAX_ALIAS_SESSIONS }) }}
      </p>
      <BanFields
        v-model:reason="reason"
        :options="ban"
        :scope-count="scopeCount"
        :known="known"
        :redacted="redacted"
        id-prefix="hban"
        :note="target?.online ? t('history.banNoteOnline') : t('history.banNote')"
      />
      <AnnounceField
        v-if="canAnnounce && target"
        v-model="announce"
        kind="ban"
        :name="target.name"
        :reason="reason"
        :minutes="ban.duration"
      />
    </form>
    <template #footer>
      <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
      <button type="submit" form="hist-ban-form" class="btn btn-danger" :disabled="!canSubmit">
        <BanIcon :size="17" aria-hidden="true" />{{
          ban.reach !== 'server' && scopeCount > 1
            ? t('players.banConfirmN', { n: scopeCount })
            : t('players.banConfirm')
        }}
      </button>
    </template>
  </Dialog>
</template>
