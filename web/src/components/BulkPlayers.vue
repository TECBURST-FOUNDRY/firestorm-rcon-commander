<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// One action for several players: what is asked and sent for each kind. Asking, sending one request per player and telling
// the end is BulkRun.vue; the calls are those of the single action (lib/playerActions.ts).
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriangleAlert } from 'lucide-vue-next'
import BulkRun from './BulkRun.vue'
import BanFields, { BAN_REASONS } from './BanFields.vue'
import type { TargetPlayer } from './PlayerDialogs.vue'
import { playerShown } from '../i18n/bidi'
import type { BanReach, PlayerAction } from '../api'
import { gameReason } from '../lib/announce'
import { chosenList, defaultChosen, type KnownIds } from '../lib/banIds'
import { useBanReach } from '../lib/banReach'
import { playerTargets, Refused, sendAction, sendBan } from '../lib/playerActions'
import { privateAction, sayAs } from '../lib/sayAs'
import { useServer } from '../lib/serverContext'
import { useAuth } from '../stores/auth'

export type BulkKind =
  'kick' | 'mute' | 'unmute' | 'ban' | 'warn' | 'message' | 'team' | 'spectate' | 'unspectate' | 'kill'
/** `settled`: the ones it worked for. */
const emit = defineEmits<{ settled: [ids: string[]]; closed: [] }>()
const { t } = useI18n()
const ctx = useServer()
const auth = useAuth()
const br = useBanReach()

const run = ref<{ ask: () => void; running: () => boolean }>()
const kind = ref<BulkKind>('kick')
const label = ref('')
const targets = ref<TargetPlayer[]>([])
const bots = ref(0)
const reason = ref('')
const text = ref('')
const force = ref(false)
const announce = ref(true)
const ban = reactive({
  duration: 10080,
  reach: 'all' as BanReach,
  tags: [] as string[],
  ids: { hwid: true, steamId: true, uuid: true, ip: false },
})
const NO_IDS: KnownIds = { hwid: '', steamId: '', uuid: '', ip: '' }

const known = (p: TargetPlayer): KnownIds => ({
  hwid: p.hwid || p.keys?.hwid || '',
  steamId: p.steamId || p.keys?.steamId || '',
  uuid: p.uuid || p.keys?.uuid || '',
  ip: p.ip || p.keys?.ip || '',
})
const isText = computed(() => kind.value === 'warn' || kind.value === 'message')
const canAnnounce = computed(() => ['kick', 'mute', 'ban'].includes(kind.value) && auth.canAny('chat.send'))
const tell = computed(() => canAnnounce.value && announce.value)
const askWhy = computed(() => kind.value === 'kick' || (kind.value === 'mute' && tell.value))
const title = computed(() => t('bulk.title', { action: label.value, n: targets.value.length }, targets.value.length))
const scopeCount = computed(() => br.count(ban))
const danger = computed(() => ['kick', 'ban', 'kill'].includes(kind.value))
const ready = computed(() =>
  kind.value === 'ban' ? !!reason.value.trim() && br.valid(ban) : !isText.value || !!text.value.trim(),
)

function show(k: BulkKind, name: string, players: TargetPlayer[]) {
  if (run.value?.running()) return
  const pick = playerTargets(k, players)
  kind.value = k
  label.value = name
  bots.value = pick.bots
  targets.value = pick.targets
  reason.value = ''
  text.value = ''
  announce.value = true
  force.value = targets.value.some((p) => p.admin) // as for one player: a plain kick does nothing to an admin of the game
  ban.duration = 10080
  ban.reach = br.defaultChoice().reach
  ban.tags = br.defaultChoice().tags
  run.value?.ask()
}

/** Everything typed is read before the first request, so that all get the same. */
function sender(): (p: TargetPlayer) => Promise<unknown> {
  const id = ctx.id.value
  const why = gameReason(reason.value, t)
  const say = tell.value
  if (kind.value === 'ban') {
    const input = {
      reason: why,
      durationMinutes: ban.duration || undefined,
      reach: ban.reach,
      tags: ban.reach === 'tags' ? [...ban.tags] : undefined,
      announce: say || undefined,
    }
    return (p) => {
      const ids = chosenList(defaultChosen(known(p)), known(p))
      // never by the IP without being asked: it is shared by a whole house
      return ids.length
        ? sendBan(id, p, { ...input, identifiers: ids })
        : Promise.reject(new Refused(known(p).ip ? t('bulk.noId') : t('errors.no_identifier')))
    }
  }
  const action: PlayerAction =
    kind.value === 'kick' && force.value
      ? 'forcekick'
      : kind.value === 'message'
        ? privateAction(sayAs.value)
        : kind.value
  const words = isText.value ? text.value.trim() : askWhy.value ? why || undefined : undefined
  return (p) => sendAction(id, action, p, words, say && !p.bot)
}
function onSettled(ok: TargetPlayer[]) {
  emit(
    'settled',
    ok.map((p) => p.id),
  )
}
defineExpose({ show })
</script>

<template>
  <BulkRun
    ref="run"
    :title="title"
    :targets="targets"
    :name-of="playerShown"
    :sender="sender"
    :after="() => ctx.reload()"
    :ready="ready"
    :danger="danger"
    :ban="kind === 'ban'"
    :failed-text="(n: number) => t('bulk.failed', { n }, n)"
    :unsent-text="(n: number) => t('bulk.notSent', { n }, n)"
    @settled="onSettled"
    @closed="emit('closed')"
  >
    <template #before>
      <p v-if="bots" class="m-0 text-muted">{{ t('bulk.botsOut', { n: bots }, bots) }}</p>
      <p v-if="kind === 'kick'" class="m-0 text-muted">{{ t('bulk.kickNote') }}</p>
    </template>
    <template #fields>
      <BanFields
        v-if="kind === 'ban'"
        v-model:reason="reason"
        :options="ban"
        :scope-count="scopeCount"
        :known="NO_IDS"
        :note="t('bulk.banNote')"
        id-prefix="bulk"
        ><template #ids
          ><p class="m-0 text-muted">{{ t('bulk.banBy') }}</p></template
        ></BanFields
      >
      <div v-if="askWhy">
        <label class="label" for="bulk-why">{{ t('players.reason') }}</label>
        <input id="bulk-why" v-model="reason" class="input" autocomplete="off" maxlength="200" />
        <div class="mt-2 flex flex-wrap gap-2" role="group" :aria-label="t('players.reasonChoices')">
          <button
            v-for="r in BAN_REASONS"
            :key="r"
            type="button"
            class="chip"
            :aria-pressed="reason === t(`players.reason_${r}`)"
            @click="reason = reason === t(`players.reason_${r}`) ? '' : t(`players.reason_${r}`)"
          >
            {{ t(`players.reason_${r}`) }}
          </button>
        </div>
      </div>
      <div v-if="isText">
        <label class="label" for="bulk-text">{{
          t(kind === 'warn' ? 'players.warnLabel' : 'players.messageLabel')
        }}</label><textarea id="bulk-text" v-model="text" class="input" rows="3" maxlength="200" />
      </div>
      <label v-if="kind === 'kick'" class="check"
        ><input v-model="force" type="checkbox" />{{ t('players.forceKick') }}</label
      >
      <label v-if="canAnnounce" class="check"
        ><input v-model="announce" type="checkbox" />{{ t('announce.tell') }}</label
      >
    </template>
    <template #after>
      <p v-if="kind === 'kick' || kind === 'kill' || isText" class="m-0 flex items-start gap-2 text-warn">
        <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('bulk.noUndo') }}
      </p>
    </template>
  </BulkRun>
</template>
