<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { privateAction, sayAs } from '../lib/sayAs'
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ArrowLeftRight,
  Ban as BanIcon,
  ChevronRight,
  Eye,
  EyeOff,
  LogOut,
  MessageSquare,
  ShieldOff,
  ShieldPlus,
  Skull,
  TriangleAlert,
  Volume2,
  VolumeX,
} from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import { confirm, confirmTwice } from './confirm'
import AnnounceField from './AnnounceField.vue'
import BanFields, { BAN_REASONS as REASONS } from './BanFields.vue'
import type { BanReach, IdKeys, PlayerAction } from '../api'
import { errorMessage, iso } from '../i18n'
import { playerShown } from '../i18n/bidi'
import { gameReason } from '../lib/announce'
import { Refused, sendAction, sendBan, useInFlight } from '../lib/playerActions'
import { dropSecondClick, heldEnter } from '../lib/bulk'
import { samePerson } from '../lib/pickedPlayers'
import { canBanBy, chosenList, defaultChosen, type KnownIds } from '../lib/banIds'
import { useServer } from '../lib/serverContext'
import { useServerPerms } from '../lib/perms'
import { useBanReach } from '../lib/banReach'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'

export interface TargetPlayer {
  id: string
  name: string
  joinedAt?: string | null
  team: string
  muted?: boolean
  admin?: boolean
  bot?: boolean
  note?: string
  spectator?: boolean
  hwid?: string
  steamId?: string
  uuid?: string
  ip?: string
  keys?: IdKeys
}

const { t } = useI18n()
const ctx = useServer()
const toasts = useToasts()
const perms = useServerPerms()
const br = useBanReach()
const auth = useAuth()
const target = ref<TargetPlayer | null>(null)
const mode = ref<'kick' | 'mute' | 'ban' | 'more' | 'text' | null>(null)
const quick = ref(false)
/** opened for this text alone: there is no list of actions to go back to */
const direct = ref(false)
const textKind = ref<'warn' | 'message'>('warn')
const inFlight = useInFlight()
const busy = computed(() => inFlight.busy(ctx.id.value, target.value?.id))
/** counts the openings (a form opened from the sheet is one too), so that an answer that comes late knows whether its dialog is still the one that is open */
let turn = 0
const reason = ref('')
const text = ref('')
const force = ref(false)
// players should see that somebody looks after the server, so this starts ticked
const announce = ref(true)
/** The server speaks only where the account may (chat.send); nobody misses a bot. */
const canAnnounce = computed(() => auth.canAny('chat.send') && !target.value?.bot)
// shared bans are the default: the owner wants one ban to hold across the fleet
const ban = reactive({
  duration: 10080,
  reach: 'all' as BanReach,
  tags: [] as string[],
  ids: defaultChosen({ hwid: '', steamId: '', uuid: '', ip: '' }),
})
// without players.view_identifiers the values are empty and keys say which identifiers are known; the server resolves them
const redacted = computed(() => !perms.sees.value)
const known = computed<KnownIds>(() => ({
  hwid: target.value?.hwid || target.value?.keys?.hwid || '',
  steamId: target.value?.steamId || target.value?.keys?.steamId || '',
  uuid: target.value?.uuid || target.value?.keys?.uuid || '',
  ip: target.value?.ip || target.value?.keys?.ip || '',
}))
/** The player of an open dialog left, or her number belongs to someone else now: the list says so before the server has to. */
const gone = computed(() => {
  const p = target.value
  const list = ctx.detail.value?.playerList
  if (!p || mode.value === null || !list) return false
  const live = list.find((x) => x.id === p.id)
  return !live || !samePerson(p, live)
})
const canBan = computed(
  () => !busy.value && !gone.value && !!reason.value.trim() && canBanBy(ban.ids, known.value) && br.valid(ban),
)
const scopeCount = computed(() => br.count(ban))

/** The reason of a mute is only for the players. */
const askWhy = computed(() => mode.value === 'kick' || announce.value)

const open = computed({
  get: () => mode.value !== null,
  set: (v) => {
    if (!v) mode.value = null
  },
})
const title = computed(() => {
  const p = target.value,
    n = p ? playerShown(p) : ''
  return mode.value === 'kick'
    ? t('players.kickTitle', { name: n })
    : mode.value === 'mute'
      ? t('players.muteTitle', { name: n })
      : mode.value === 'ban'
        ? t('players.banTitle', { name: n })
        : mode.value === 'text'
          ? t(textKind.value === 'warn' ? 'players.warnTitle' : 'players.messageTitle', { name: n })
          : iso(n)
})

function show(kind: 'kick' | 'mute' | 'ban' | 'more' | 'quick', p: TargetPlayer) {
  turn++
  quick.value = kind === 'quick'
  direct.value = false
  if (kind === 'quick') kind = 'more'
  target.value = p
  reason.value = ''
  text.value = ''
  force.value = !!p.admin // a plain kick does nothing to an admin of the game
  announce.value = true
  ban.duration = 10080
  ban.reach = br.defaultChoice().reach
  ban.tags = br.defaultChoice().tags
  ban.ids = defaultChosen(known.value)
  mode.value = kind
}
async function run(action: PlayerAction, p: TargetPlayer, txt?: string, okKey?: string, tell?: boolean) {
  const mine = turn
  await inFlight.once(ctx.id.value, p.id, action, async () => {
    try {
      await sendAction(ctx.id.value, action, p, txt, tell)
      toasts.ok(t(okKey ?? `players.done_${action}`, { name: playerShown(p) }))
      finish(mine)
    } catch (e) {
      if (e instanceof Refused) {
        toasts.error(t('errors.rcon_error', { message: e.message }))
        finish(mine)
      } else toasts.error(errorMessage(e), (e as { params?: { message?: string } }).params?.message)
    }
  })
}
/** Closes the dialog the action came from, not one that was opened for somebody else meanwhile. */
function finish(mine: number) {
  if (mine === turn) mode.value = null
  void ctx.reload()
}
const tell = computed(() => canAnnounce.value && announce.value)
/** Kick or mute with a reason; the reason of a mute is only in the announcement. */
function remove(why: string) {
  const text = gameReason(why, t) || undefined
  if (mode.value === 'mute') return run('mute', target.value!, text, 'players.done_mute', tell.value)
  return run(force.value ? 'forcekick' : 'kick', target.value!, text, 'players.done_kick', tell.value)
}
async function doBan() {
  const p = target.value!
  if (!canBan.value) return
  const mine = turn
  await inFlight.once(ctx.id.value, p.id, 'ban', async () => {
    try {
      await sendBan(ctx.id.value, p, {
        reason: gameReason(reason.value, t),
        durationMinutes: ban.duration || undefined,
        reach: ban.reach,
        tags: ban.reach === 'tags' ? ban.tags : undefined,
        identifiers: chosenList(ban.ids, known.value),
        announce: tell.value || undefined,
      })
      toasts.ok(
        ban.reach === 'all'
          ? t('reach.bannedAll', { name: playerShown(p), n: scopeCount.value })
          : scopeCount.value > 1
            ? t('players.done_ban_all', { name: playerShown(p), n: scopeCount.value })
            : t('players.done_ban', { name: playerShown(p) }),
      )
      finish(mine)
    } catch (e) {
      toasts.error(errorMessage(e))
    }
  })
}
function askText(kind: 'warn' | 'message') {
  turn++
  textKind.value = kind
  text.value = ''
  mode.value = 'text'
}
function sendText() {
  if (text.value.trim())
    void run(textKind.value === 'message' ? privateAction(sayAs.value) : 'warn', target.value!, text.value.trim())
}
/** No undo, so it asks; the console does the same for this command. The sheet closes first: a question never sits on a sheet. */
async function kill(p: TargetPlayer) {
  mode.value = null
  if (
    await confirm({
      title: t('players.killTitle', { name: playerShown(p) }),
      body: t('players.killBody'),
      confirmLabel: t('players.kill'),
      danger: true,
    })
  )
    await run('kill', p)
}
/** An admin of the game may do everything there, so it asks twice. */
async function makeAdmin(p: TargetPlayer) {
  mode.value = null
  const name = playerShown(p)
  if (
    await confirmTwice(
      {
        title: t('players.makeAdminTitle', { name }),
        body: t('players.makeAdminBody', { name }),
        confirmLabel: t('players.makeAdmin'),
        danger: true,
      },
      {
        title: t('players.makeAdminSureTitle'),
        body: t('players.makeAdminSure', { name }),
        confirmLabel: t('players.makeAdminYes'),
        danger: true,
      },
    )
  )
    await run('makeadmin', p)
}
/** The game can only take the rights away by throwing the player out. */
async function revokeAdmin(p: TargetPlayer) {
  mode.value = null
  if (
    await confirm({
      title: t('players.revokeAdminTitle', { name: playerShown(p) }),
      body: t('players.revokeAdminBody', { name: playerShown(p) }),
      confirmLabel: t('players.revokeAdminYes'),
      danger: true,
    })
  )
    await run('revokeadmin', p)
}
/** A mute asks for the reason only to announce it; without an announcement there is nothing to ask. */
function toggleMute(p: TargetPlayer) {
  if (p.muted) return run('unmute', p, undefined, 'players.done_unmute')
  if (auth.canAny('chat.send') && !p.bot) return show('mute', p)
  return run('mute', p, undefined, 'players.done_mute')
}

/** One action by itself, from the menu of a row: the same questions as in the sheet. */
function act(
  kind: 'warn' | 'message' | 'team' | 'spectate' | 'unspectate' | 'kill' | 'makeadmin' | 'revokeadmin',
  p: TargetPlayer,
) {
  if (kind === 'kill') return kill(p)
  if (kind === 'makeadmin') return makeAdmin(p)
  if (kind === 'revokeadmin') return revokeAdmin(p)
  if (kind !== 'warn' && kind !== 'message') return run(kind, p)
  show('more', p)
  askText(kind)
  direct.value = true
}

const emit = defineEmits<{ closed: [] }>()
defineExpose({ show, act, toggleMute, busyWith: (id: string) => inFlight.busy(ctx.id.value, id) })
</script>

<template>
  <Dialog
    v-model="open"
    :title="title"
    :description="mode === 'more' ? target?.note : undefined"
    :ban="mode === 'ban'"
    @keydown.capture="heldEnter($event) && $event.preventDefault()"
    @click.capture="dropSecondClick"
    @closed="emit('closed')"
  >
    <p v-if="gone" class="m-0 mb-3 text-danger-text" role="alert" data-testid="player-gone">
      {{ t('players.targetChanged') }}
    </p>
    <!-- Kick and mute: one tap on a reason does it -->
    <div v-if="mode === 'kick' || mode === 'mute'" class="flex flex-col gap-3">
      <p class="m-0 text-muted">
        {{
          mode === 'kick'
            ? t('players.kickHint')
            : askWhy
              ? `${t('players.muteHint')} ${t('players.muteTap')}`
              : t('players.muteHint')
        }}
      </p>
      <AnnounceField
        v-if="canAnnounce && target"
        v-model="announce"
        :kind="mode"
        :name="target.name"
        :reason="reason"
      />
      <div class="grid grid-cols-2 gap-2">
        <button
          type="button"
          class="btn btn-danger col-span-2 leading-tight whitespace-normal"
          :disabled="busy || gone"
          data-autofocus
          data-testid="no-reason"
          @click="remove('')"
        >
          {{ mode === 'kick' ? t('players.kickNoReason') : askWhy ? t('players.muteNoReason') : t('players.mute') }}
        </button>
        <template v-if="askWhy"
          ><button
            v-for="r in REASONS"
            :key="r"
            type="button"
            class="btn leading-tight whitespace-normal"
            :disabled="busy || gone"
            @click="remove(t(`players.reason_${r}`))"
          >
            {{ t(`players.reason_${r}`) }}
          </button></template
        >
      </div>
      <form v-if="askWhy" class="flex gap-2" @submit.prevent="remove(reason.trim())">
        <label class="sr-only" for="kick-reason">{{ t('players.reason') }}</label>
        <input
          id="kick-reason"
          v-model="reason"
          class="input"
          autocomplete="off"
          :placeholder="t('players.customReason')"
        />
        <button type="submit" class="btn btn-danger" :disabled="busy || gone || !reason.trim()">
          {{ mode === 'kick' ? t('players.kick') : t('players.muteShort') }}
        </button>
      </form>
      <label v-if="mode === 'kick'" class="check"
        ><input v-model="force" type="checkbox" />{{ t('players.forceKick') }}</label
      >
    </div>

    <!-- Ban -->
    <form v-else-if="mode === 'ban'" id="ban-form" class="flex flex-col gap-4" @submit.prevent="doBan()">
      <BanFields
        v-model:reason="reason"
        :options="ban"
        :scope-count="scopeCount"
        :known="known"
        :redacted="redacted"
        id-prefix="ban"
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

    <!-- Actions. "quick": the phone's list rows have no buttons of their own, so the sheet holds every action. What cannot be
         taken back stands apart at the end, away from the harmless ones. -->
    <div v-else-if="mode === 'more' && target" class="grid gap-3">
      <div
        v-if="perms.can('players.message') || (quick && ['players.kick', 'players.mute'].some(perms.can))"
        class="list"
      >
        <button
          v-if="quick && perms.can('players.kick')"
          type="button"
          class="row"
          data-testid="act-kick"
          @click="show('kick', target)"
        >
          <LogOut :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('players.kick')
          }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
        <button
          v-if="quick && perms.can('players.mute')"
          type="button"
          class="row"
          :disabled="busy"
          data-testid="act-mute"
          @click="toggleMute(target)"
        >
          <Volume2 v-if="target.muted" :size="20" class="flex-none text-muted" aria-hidden="true" /><VolumeX
            v-else
            :size="20"
            class="flex-none text-muted"
            aria-hidden="true"
          /><span class="row-title">{{ target.muted ? t('players.unmute') : t('players.mute') }}</span
          ><ChevronRight v-if="!target.muted && canAnnounce" :size="18" class="row-end" aria-hidden="true" />
        </button>
        <button v-if="perms.can('players.message')" type="button" class="row" @click="askText('warn')">
          <TriangleAlert :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('players.warn')
          }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
        <button v-if="perms.can('players.message')" type="button" class="row" @click="askText('message')">
          <MessageSquare :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('players.message')
          }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
      </div>
      <div v-if="perms.can('players.manage')" class="list">
        <button type="button" class="row" :disabled="busy" @click="run('team', target)">
          <ArrowLeftRight :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('players.team')
          }}</span>
        </button>
        <button
          type="button"
          class="row"
          :disabled="busy"
          @click="run(target.spectator ? 'unspectate' : 'spectate', target)"
        >
          <EyeOff v-if="!target.spectator" :size="20" class="flex-none text-muted" aria-hidden="true" /><Eye
            v-else
            :size="20"
            class="flex-none text-muted"
            aria-hidden="true"
          /><span class="row-title">{{ target.spectator ? t('players.unspectate') : t('players.spectate') }}</span>
        </button>
      </div>
      <div v-if="!target.bot && perms.can(target.admin ? 'players.kick' : 'console.run')" class="list">
        <button
          v-if="target.admin"
          type="button"
          class="row row-danger"
          :disabled="busy"
          data-testid="act-revoke-admin"
          @click="revokeAdmin(target)"
        >
          <ShieldOff :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
            t('players.revokeAdmin')
          }}</span>
        </button>
        <button
          v-else
          type="button"
          class="row"
          :disabled="busy"
          data-testid="act-make-admin"
          @click="makeAdmin(target)"
        >
          <ShieldPlus :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('players.makeAdmin')
          }}</span>
        </button>
      </div>
      <div v-if="perms.can('players.manage') || (quick && perms.can('players.ban'))" class="list">
        <button
          v-if="quick && perms.can('players.ban')"
          type="button"
          class="row row-danger"
          :disabled="target.bot"
          data-testid="act-ban"
          @click="show('ban', target)"
        >
          <BanIcon :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
            t('players.ban')
          }}</span
          ><ChevronRight :size="18" class="row-end" aria-hidden="true" />
        </button>
        <button
          v-if="perms.can('players.manage')"
          type="button"
          class="row row-danger"
          :disabled="busy"
          data-testid="act-kill"
          @click="kill(target)"
        >
          <Skull :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{
            t('players.kill')
          }}</span>
        </button>
      </div>
      <slot v-if="quick" name="identity" :player="target" />
    </div>

    <!-- Warn / private message -->
    <form v-else-if="mode === 'text'" id="text-form" class="flex flex-col gap-2" @submit.prevent="sendText">
      <label class="label" for="player-text">{{
        t(textKind === 'warn' ? 'players.warnLabel' : 'players.messageLabel')
      }}</label>
      <textarea id="player-text" v-model="text" class="input" rows="3" maxlength="200" />
    </form>

    <template v-if="mode === 'ban' || mode === 'text'" #footer>
      <template v-if="mode === 'ban'">
        <button type="button" class="btn" @click="mode = null">{{ t('common.cancel') }}</button>
        <button type="submit" form="ban-form" class="btn btn-danger" :disabled="!canBan">
          {{
            ban.reach !== 'server' && scopeCount > 1
              ? t('players.banConfirmN', { n: scopeCount })
              : t('players.banConfirm')
          }}
        </button>
      </template>
      <template v-else-if="mode === 'text'">
        <button type="button" class="btn" @click="mode = direct ? null : 'more'">
          {{ direct ? t('common.cancel') : t('common.back') }}
        </button>
        <button type="submit" form="text-form" class="btn btn-primary" :disabled="busy || gone || !text.trim()">
          {{ t('players.send') }}
        </button>
      </template>
    </template>
  </Dialog>
</template>
