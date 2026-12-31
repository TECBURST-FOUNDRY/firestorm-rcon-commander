<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// One action for several players: asks once with their number and names, sends one request per player through the same
// calls as the single action (lib/playerActions.ts), and names the ones it failed for.
import { computed, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriangleAlert } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import MaskedText from './MaskedText.vue'
import BanFields, { BAN_REASONS } from './BanFields.vue'
import type { TargetPlayer } from './PlayerDialogs.vue'
import type { BanReach, PlayerAction } from '../api'
import { errorMessage } from '../i18n'
import { bulkEnd, closeJob, heldEnter, runBulk, type BulkJob, type BulkResult } from '../lib/bulk'
import { gameReason } from '../lib/announce'
import { chosenList, defaultChosen, type KnownIds } from '../lib/banIds'
import { useBanReach } from '../lib/banReach'
import { Refused, sendAction, sendBan } from '../lib/playerActions'
import { privateAction, sayAs } from '../lib/sayAs'
import { useServer } from '../lib/serverContext'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'

export type BulkKind = 'kick' | 'mute' | 'unmute' | 'ban' | 'warn' | 'message' | 'team' | 'spectate' | 'unspectate' | 'kill'
/** `settled`: the ones it worked for. */
const emit = defineEmits<{ settled: [ids: string[]]; closed: [] }>()
const { t } = useI18n()
const ctx = useServer()
const auth = useAuth()
const toasts = useToasts()
const br = useBanReach()

const kind = ref<BulkKind>('kick')
const label = ref('')
const phase = ref<'ask' | 'run' | 'end' | null>(null)
/** Whom it is for, as they were when the dialog opened: the list moves on meanwhile, the server checks each of them. */
const targets = ref<TargetPlayer[]>([])
const bots = ref(0)
const reason = ref('')
const text = ref('')
const force = ref(false)
const announce = ref(true)
const done = ref(0)
const result = ref<BulkResult<TargetPlayer>>({ ok: [], failed: [], unsent: [] })
const ban = reactive({ duration: 10080, reach: 'all' as BanReach, tags: [] as string[], ids: { hwid: true, steamId: true, uuid: true, ip: false } })
const NO_IDS: KnownIds = { hwid: '', steamId: '', uuid: '', ip: '' }

const known = (p: TargetPlayer): KnownIds => ({ hwid: p.hwid || p.keys?.hwid || '', steamId: p.steamId || p.keys?.steamId || '', uuid: p.uuid || p.keys?.uuid || '', ip: p.ip || p.keys?.ip || '' })
const isText = computed(() => kind.value === 'warn' || kind.value === 'message')
const canAnnounce = computed(() => ['kick', 'mute', 'ban'].includes(kind.value) && auth.canAny('chat.send'))
const tell = computed(() => canAnnounce.value && announce.value)
const askWhy = computed(() => kind.value === 'kick' || (kind.value === 'mute' && tell.value))
const title = computed(() => t('bulk.title', { action: label.value, n: targets.value.length }, targets.value.length))
const scopeCount = computed(() => br.count(ban))
const danger = computed(() => ['kick', 'ban', 'kill'].includes(kind.value))
const ready = computed(() => targets.value.length > 0 && (kind.value === 'ban' ? !!reason.value.trim() && br.valid(ban) : !isText.value || !!text.value.trim()))
const unsent = computed(() => result.value.unsent.length)
const job = shallowRef<BulkJob | null>(null)
const stopped = computed(() => !!job.value?.stopped)
// the page is left or the window became narrow: nothing goes on unseen, and how far it came is told
onBeforeUnmount(() => { if (job.value) { job.value.stopped = true; job.value.hidden = true } })

function show(k: BulkKind, name: string, players: TargetPlayer[]) {
  if (phase.value === 'run') return
  // the game's bots come back by themselves and have nothing to ban or to read
  const out = ['ban', 'warn', 'message'].includes(k) ? players.filter((p) => p.bot) : []
  kind.value = k; label.value = name; bots.value = out.length
  targets.value = players.filter((p) => !out.includes(p))
  reason.value = ''; text.value = ''; announce.value = true; done.value = 0
  force.value = targets.value.some((p) => p.admin) // as for one player: a plain kick does nothing to an admin of the game
  ban.duration = 10080; ban.reach = br.defaultChoice().reach; ban.tags = br.defaultChoice().tags
  result.value = { ok: [], failed: [], unsent: [] }
  phase.value = 'ask'
}

/** Everything typed is read before the first request, so that all get the same. */
function sender(): (p: TargetPlayer) => Promise<unknown> {
  const id = ctx.id.value
  const why = gameReason(reason.value, t)
  const say = tell.value
  if (kind.value === 'ban') {
    const input = { reason: why, durationMinutes: ban.duration || undefined, reach: ban.reach, tags: ban.reach === 'tags' ? [...ban.tags] : undefined, announce: say || undefined }
    return (p) => {
      const ids = chosenList(defaultChosen(known(p)), known(p))
      // never by the IP without being asked: it is shared by a whole house
      return ids.length ? sendBan(id, p, { ...input, identifiers: ids }) : Promise.reject(new Refused(known(p).ip ? t('bulk.noId') : t('errors.no_identifier')))
    }
  }
  const action: PlayerAction = kind.value === 'kick' && force.value ? 'forcekick' : kind.value === 'message' ? privateAction(sayAs.value) : kind.value
  const words = isText.value ? text.value.trim() : askWhy.value ? why || undefined : undefined
  return (p) => sendAction(id, action, p, words, say && !p.bot)
}
async function go() {
  if (!ready.value || phase.value !== 'ask') return
  const send = sender()
  const list = targets.value
  const name = title.value
  const me: BulkJob = job.value = reactive({ stopped: false, hidden: false })
  phase.value = 'run'
  const r = await runBulk(list, send, (n) => { if (job.value === me) done.value = n }, () => me.stopped)
  emit('settled', r.ok.map((p) => p.id))
  void ctx.reload()
  const sum = `${name}. ${t('bulk.done', { n: r.ok.length, total: list.length })}`
  const end = bulkEnd(r, me.hidden)
  if (end === 'show') { result.value = r; phase.value = 'end'; return }
  if (end === 'ok') { toasts.ok(sum); phase.value = null; return }
  // the dialog is gone, and may be open for something else by now
  toasts.info(r.unsent.length ? `${sum} ${t('bulk.notSent', { n: r.unsent.length }, r.unsent.length)}` : sum, r.failed.length ? `${t('bulk.failed', { n: r.failed.length }, r.failed.length)} ${r.failed.map((f) => f.target.name).join(', ')}` : undefined)
}
const why = (e: unknown) => (e instanceof Refused ? e.message : errorMessage(e))
/** Closing while it runs stops it, and the result is shown. Closing again does not wait for the request on its way: a message tells the end. */
const open = computed({ get: () => phase.value !== null, set: (v) => { if (v) return; if (phase.value === 'run' && job.value) { closeJob(job.value); if (!job.value.hidden) return } phase.value = null } })
/** A double click on the button that starts it: the dialog is smaller by then, and the second click would hit Stop, Close or the backdrop. */
const onSecondClick = (e: MouseEvent) => { if (phase.value !== 'ask' && e.detail > 1) { e.preventDefault(); e.stopImmediatePropagation() } }
watch(phase, (v) => { if (v === null) emit('closed') })
defineExpose({ show })
</script>

<template>
  <Dialog v-model="open" :title="title" :ban="kind === 'ban'" @keydown.capture="heldEnter($event) && $event.preventDefault()" @click.capture="onSecondClick">
    <div class="flex flex-col gap-4" data-testid="bulk-dialog">
      <template v-if="phase === 'ask'">
        <p class="m-0 max-h-[7.5em] overflow-y-auto font-semibold [overflow-wrap:anywhere]" data-testid="bulk-names">{{ targets.map((p) => p.name).join(', ') }}</p>
        <p v-if="bots" class="m-0 text-muted">{{ t('bulk.botsOut', { n: bots }, bots) }}</p>
        <p v-if="kind === 'kick'" class="m-0 text-muted">{{ t('bulk.kickNote') }}</p>
        <form id="bulk-form" class="flex flex-col gap-4" @submit.prevent="go">
          <BanFields v-if="kind === 'ban'" v-model:reason="reason" :options="ban" :scope-count="scopeCount" :known="NO_IDS" :note="t('bulk.banNote')" id-prefix="bulk"><template #ids><p class="m-0 text-muted">{{ t('bulk.banBy') }}</p></template></BanFields>
          <div v-if="askWhy">
            <label class="label" for="bulk-why">{{ t('players.reason') }}</label>
            <input id="bulk-why" v-model="reason" class="input" autocomplete="off" maxlength="200" />
            <div class="mt-2 flex flex-wrap gap-2" role="group" :aria-label="t('players.reasonChoices')"><button v-for="r in BAN_REASONS" :key="r" type="button" class="chip" :aria-pressed="reason === t(`players.reason_${r}`)" @click="reason = reason === t(`players.reason_${r}`) ? '' : t(`players.reason_${r}`)">{{ t(`players.reason_${r}`) }}</button></div>
          </div>
          <div v-if="isText"><label class="label" for="bulk-text">{{ t(kind === 'warn' ? 'players.warnLabel' : 'players.messageLabel') }}</label><textarea id="bulk-text" v-model="text" class="input" rows="3" maxlength="200" /></div>
          <label v-if="kind === 'kick'" class="check"><input v-model="force" type="checkbox" />{{ t('players.forceKick') }}</label>
          <label v-if="canAnnounce" class="check"><input v-model="announce" type="checkbox" />{{ t('announce.tell') }}</label>
        </form>
        <p v-if="kind === 'kick' || kind === 'kill' || isText" class="m-0 flex items-start gap-2 text-warn"><TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('bulk.noUndo') }}</p>
      </template>
      <div v-else-if="phase === 'run'" class="flex flex-col gap-2">
        <p class="num m-0 font-semibold" role="status">{{ t('bulk.progress', { done, n: targets.length }) }}</p>
        <progress class="h-2 w-full accent-[var(--accent)]" :value="done" :max="targets.length" :aria-label="title" />
      </div>
      <div v-else class="flex flex-col gap-3" data-testid="bulk-result">
        <p class="m-0" role="status">{{ t('bulk.done', { n: result.ok.length, total: targets.length }) }}</p>
        <p v-if="unsent" class="m-0">{{ t('bulk.notSent', { n: unsent }, unsent) }}</p>
        <div v-if="result.failed.length" role="alert">
          <p class="m-0 font-semibold text-danger-text">{{ t('bulk.failed', { n: result.failed.length }, result.failed.length) }}</p>
          <ul class="m-0 mt-1 list-none p-0"><li v-for="f in result.failed" :key="f.target.id" class="border-t border-border py-1.5 [overflow-wrap:anywhere]"><strong>{{ f.target.name }}</strong><span class="block text-muted"><MaskedText :text="why(f.error)" /></span></li></ul>
        </div>
      </div>
    </div>
    <template #footer>
      <template v-if="phase === 'ask'">
        <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
        <button type="submit" form="bulk-form" class="btn" :class="danger ? 'btn-danger' : 'btn-primary'" :disabled="!ready" data-testid="bulk-go">{{ title }}</button>
      </template>
      <!-- at the other end than the button that started it -->
      <button v-else-if="phase === 'run'" type="button" class="btn me-auto" :disabled="stopped" data-testid="bulk-stop" @click="job && (job.stopped = true)">{{ t('bulk.stop') }}</button>
      <button v-else type="button" class="btn" @click="open = false">{{ t('common.close') }}</button>
    </template>
  </Dialog>
</template>
