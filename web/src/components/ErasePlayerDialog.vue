<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// "Remove player data" (docs/api.md, "Removing a person's data"), in two steps inside one dialog: the preview with every
// identity that shares a history entry with the start (pick what goes, the counts follow the picks), then the confirmation
// that says it cannot be undone and what stays. Needs players.erase and a fresh login (the existing re-login dialog).
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Loader2, TriangleAlert } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import Sensitive from './Sensitive.vue'
import { api, type EraseIdentity, type ErasePreview, type EraseResult, type EraseStart } from '../api'
import { errorMessage } from '../i18n'
import { reauthed } from '../lib/adminReauth'
import { fmtDateTime, fmtNumber } from '../lib/format'
import { canContinue, eraseErrorMessage, failureOf, identKey, picksOf, removesAlone, selectionAfter, sensitiveKind, whoseOf, worthShowing, type EraseWhose } from '../lib/erase'

const emit = defineEmits<{ erased: [EraseResult] }>()
const { t } = useI18n()
const COUNTS = ['sessions', 'logLines', 'checks', 'audit', 'bans'] as const
const NOT_BANS = ['sessions', 'logLines', 'checks', 'audit'] as const

const start = ref<EraseStart | null>(null)
const label = ref('')
const open = computed({ get: () => start.value !== null, set: (v) => { if (!v) { start.value = null; run++; clearTimeout(timer) } } })
const phase = ref<'preview' | 'confirm' | 'done' | 'unknown'>('preview')
const preview = ref<ErasePreview | null>(null)
const identities = ref<EraseIdentity[]>([])
const selected = ref<Set<string>>(new Set())
const bans = ref(false)
const loading = ref(false)
const counting = ref(false)
const countedFor = ref('')
const error = ref('')
const notice = ref('')
const removing = ref(false)
const result = ref<EraseResult | null>(null)
/** whose data went, as it was on the screen when it did (the preview is gone by then) */
const removed = ref<EraseWhose | null>(null)
let run = 0
let timer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => { run++; clearTimeout(timer) })

const selection = computed(() => [...selected.value].sort().join('\n'))
const picks = computed(() => picksOf(identities.value, selected.value))
const alone = computed(() => !!preview.value && removesAlone(preview.value))
const ready = computed(() => !!preview.value && (alone.value ? !counting.value && !loading.value : canContinue({ picked: picks.value.length, counting: counting.value || loading.value, countedFor: countedFor.value, selection: selection.value, hasToken: !!preview.value.token })))

function show(s: EraseStart, who = '') {
  start.value = s; label.value = who
  phase.value = 'preview'; preview.value = null; identities.value = []; selected.value = new Set(); bans.value = false; error.value = ''; notice.value = ''; result.value = null; removed.value = null; countedFor.value = ''
  void load(null, '')
}
/** The preview of the start; `keep` is the selection to carry over after the data changed. */
async function load(keep: Set<string> | null, note: string) {
  const s = start.value
  if (!s) return
  const mine = ++run
  loading.value = true; error.value = ''
  try {
    const p = await api.erasePreview(s)
    if (mine !== run) return
    preview.value = p; identities.value = p.identities
    selected.value = selectionAfter(keep, p)
    // the server counted its own preselection; another selection is counted again
    countedFor.value = keep && [...selected.value].sort().join('\n') !== p.identities.filter((i) => i.selected).map(identKey).sort().join('\n') ? '' : selection.value
    notice.value = note
    if (countedFor.value === '' && picks.value.length) void recount(true)
  } catch (e) { if (mine === run) error.value = eraseErrorMessage(e) } finally { if (mine === run) loading.value = false }
}
async function recount(now = false) {
  clearTimeout(timer)
  const s = start.value
  if (!s || !preview.value) return
  const mine = ++run
  const want = selection.value
  if (!picks.value.length) { counting.value = false; countedFor.value = want; return }
  counting.value = true
  const go = async () => {
    try {
      const p = await api.erasePreview(s, picks.value)
      if (mine !== run) return // a newer selection is on its way
      preview.value = { ...p, identities: identities.value }; countedFor.value = want; error.value = ''
    } catch (e) { if (mine === run) { error.value = eraseErrorMessage(e); countedFor.value = '' } } finally { if (mine === run) counting.value = false }
  }
  if (now) await go(); else timer = setTimeout(go, 350)
}
function toggle(i: EraseIdentity, on: boolean) {
  const next = new Set(selected.value)
  if (on) next.add(identKey(i)); else next.delete(identKey(i))
  selected.value = next
}
watch(selection, () => { if (preview.value && !loading.value) { counting.value = true; void recount() } })

const counts = computed(() => preview.value?.counts ?? { sessions: 0, logLines: 0, checks: 0, bans: 0, audit: 0 })
const linkText = (i: EraseIdentity) => i.links.map((l) => (l.via === 'start' ? t('erase.link_start') : t(`erase.link_${l.via}`))).join(' · ')
const sharedBans = computed(() => counts.value.bans)
const whose = computed(() => whoseOf(identities.value, selected.value, label.value))
const confirmCounts = computed(() => worthShowing(counts.value, NOT_BANS))
const doneCounts = computed(() => (result.value ? worthShowing(result.value, COUNTS) : []))

async function remove() {
  const s = start.value, p = preview.value
  if (!s || !p) return
  removing.value = true; error.value = ''
  try {
    const sent = await reauthed(() => api.erase(s, picks.value, bans.value, p.token))
    if (!sent) return // the check was cancelled: nothing happened
    removed.value = whose.value
    result.value = sent.value; phase.value = 'done'
    emit('erased', sent.value)
  } catch (e) {
    const f = failureOf(e)
    if (f === 'changed') { phase.value = 'preview'; await load(new Set(selected.value), t('erase.changedNotice')) }
    else if (f === 'unknown') { phase.value = 'unknown'; error.value = errorMessage(e) }
    // the person is online, or the data is still being written: nothing was changed and the same button tries again
    else if (f === 'online' || f === 'busy') error.value = eraseErrorMessage(e)
    else { phase.value = 'preview'; error.value = eraseErrorMessage(e) }
  } finally { removing.value = false }
}
async function lookAgain() { phase.value = 'preview'; error.value = ''; await load(null, '') }
defineExpose({ show })
</script>

<template>
  <Dialog v-model="open" :title="t('erase.title')" :description="label" wide>
    <div v-if="start" class="grid gap-3" data-testid="erase-dialog">
      <p v-if="error && phase !== 'unknown'" class="note-error !mt-0 flex items-start gap-2" role="alert" data-testid="erase-error"><TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" /><span class="min-w-0 flex-1">{{ error }}</span><button v-if="!preview" type="button" class="btn btn-sm flex-none" @click="load(null, '')">{{ t('common.retry') }}</button></p>

      <!-- step 1 -->
      <template v-if="phase === 'preview'">
        <div v-if="loading && !preview" class="grid gap-2" aria-busy="true" role="status"><span class="sr-only">{{ t('erase.looking') }}</span><div class="skeleton h-20" /><div class="skeleton h-20" /></div>
        <template v-else-if="preview">
          <p v-if="notice" class="m-0 rounded-lg bg-surface-2 px-3 py-2 font-semibold" role="status" data-testid="erase-notice">{{ notice }}</p>
          <p class="note !mt-0">{{ t('erase.previewIntro') }}</p>
          <p v-if="!identities.length" class="m-0">{{ t('erase.nothingToPick') }}</p>
          <ul v-else class="list" :aria-label="t('erase.identity')" data-testid="erase-identities">
            <li v-for="i in identities" :key="identKey(i)">
              <label class="flex cursor-pointer items-start gap-3 px-3 py-2.5 min-h-[var(--tap)]">
                <input type="checkbox" class="mt-0.5 h-[22px] w-[22px] flex-none accent-[var(--accent)]" :checked="selected.has(identKey(i))" :data-testid="`erase-pick-${i.kind}`" @change="toggle(i, ($event.target as HTMLInputElement).checked)" />
                <span class="grid min-w-0 flex-1 gap-0.5">
                  <span class="flex flex-wrap items-center gap-x-2 gap-y-1"><span class="tag">{{ t(`erase.kind_${i.kind}`) }}</span><Sensitive :value="i.value" :kind="sensitiveKind(i.kind)" /><span v-if="i.online" class="tag tag-warn">{{ t('erase.online') }}</span></span>
                  <span v-if="i.names.length" class="break-words font-semibold">{{ t('erase.names', { names: i.names.join(', ') }) }}</span>
                  <span class="num text-[14px] text-muted">{{ t('erase.visits', { n: fmtNumber(i.visits) }, i.visits) }} · {{ t('erase.servers', { n: fmtNumber(i.servers.length) }, i.servers.length) }}<template v-if="i.firstSeen"> · {{ t('erase.firstLast', { first: fmtDateTime(i.firstSeen), last: fmtDateTime(i.lastSeen) }) }}</template><template v-else> · {{ t('erase.never') }}</template></span>
                  <span class="text-[14px] text-muted">{{ linkText(i) }}</span>
                  <span v-if="i.links.some((l) => l.via === 'hwid') && !i.links.every((l) => l.via === 'start')" class="text-[14px] font-semibold text-warn">{{ t('erase.link_hwid_warn') }}</span>
                  <span v-if="i.shared" class="flex items-start gap-1 text-[14px] font-semibold text-warn" data-testid="erase-shared"><TriangleAlert :size="16" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('erase.shared') }}</span>
                </span>
              </label>
            </li>
          </ul>

          <div class="card px-3.5 py-2.5" aria-live="polite" :aria-busy="counting" data-testid="erase-counts">
            <h3 class="m-0 flex items-center gap-2 text-[15px] font-bold">{{ t('erase.counts') }}<Loader2 v-if="counting" :size="16" class="animate-spin text-muted" aria-hidden="true" /><span v-if="counting" class="note !m-0 font-normal">{{ t('erase.recount') }}</span></h3>
            <ul class="m-0 mt-1 grid list-none gap-0.5 p-0 num" :class="counting ? 'opacity-60' : ''">
              <li v-for="k in COUNTS.filter((c) => c !== 'bans')" :key="k">{{ t(`erase.count_${k}`, { n: fmtNumber(counts[k]) }, counts[k]) }}</li>
            </ul>
          </div>
          <div v-if="sharedBans > 0 || bans" class="card px-3.5 py-2.5">
            <label class="check !min-h-[var(--tap)] items-start"><input v-model="bans" type="checkbox" class="mt-2" data-testid="erase-bans" aria-describedby="erase-bans-h" /><span class="font-semibold">{{ t('erase.bans') }} <span class="num font-normal text-muted">({{ t('erase.count_bans', { n: fmtNumber(sharedBans) }, sharedBans) }})</span></span></label>
            <p id="erase-bans-h" class="note !mt-0 pl-8">{{ t('erase.bansHint') }}</p>
          </div>
          <p v-if="identities.length && !picks.length" class="note-error !mt-0" role="status">{{ t('erase.pickOne') }}</p>
        </template>
      </template>

      <!-- step 2 -->
      <template v-else-if="phase === 'confirm'">
        <p class="m-0 flex items-start gap-2 text-lg font-bold text-danger-text"><TriangleAlert :size="22" class="mt-0.5 flex-none" aria-hidden="true" />{{ t('erase.confirmTitle') }}</p>
        <p class="m-0">{{ t('erase.confirmBody') }}</p>
        <div class="card px-3.5 py-2.5" data-testid="erase-whose">
          <h3 class="m-0 text-[15px] font-bold">{{ t('erase.whose') }}</h3>
          <p v-if="whose.names.length" class="m-0 mt-1 break-words font-semibold">{{ t('erase.names', { names: whose.names.join(', ') }) }}</p>
          <ul class="m-0 mt-1 grid list-none gap-1 p-0"><li v-for="i in whose.idents" :key="identKey(i)" class="flex flex-wrap items-center gap-x-2 gap-y-1"><span class="tag">{{ t(`erase.kind_${i.kind}`) }}</span><Sensitive :value="i.value" :kind="sensitiveKind(i.kind)" /></li></ul>
        </div>
        <ul class="m-0 grid list-none gap-0.5 p-0 num" data-testid="erase-summary">
          <li v-for="k in confirmCounts" :key="k">{{ t(`erase.count_${k}`, { n: fmtNumber(counts[k]) }, counts[k]) }}</li>
          <li v-if="counts.bans > 0" class="font-semibold">{{ bans ? t('erase.count_bans', { n: fmtNumber(counts.bans) }, counts.bans) : t('erase.bansStay', { n: fmtNumber(counts.bans) }, counts.bans) }}</li>
        </ul>
        <div class="rounded-lg bg-surface-2 px-3 py-2"><p class="m-0 font-bold">{{ t('erase.staysTitle') }}</p><p class="m-0">{{ t('erase.stays') }}</p></div>
      </template>

      <!-- result -->
      <template v-else-if="phase === 'done' && result">
        <p class="m-0 text-lg font-bold" role="status">{{ t('erase.doneTitle') }}</p>
        <div v-if="removed && (removed.names.length || removed.idents.length)" class="card px-3.5 py-2.5" data-testid="erase-removed">
          <h3 class="m-0 text-[15px] font-bold">{{ t('erase.whoseDone') }}</h3>
          <p v-if="removed.names.length" class="m-0 mt-1 break-words font-semibold">{{ t('erase.names', { names: removed.names.join(', ') }) }}</p>
          <ul class="m-0 mt-1 grid list-none gap-1 p-0"><li v-for="i in removed.idents" :key="identKey(i)" class="flex flex-wrap items-center gap-x-2 gap-y-1"><span class="tag">{{ t(`erase.kind_${i.kind}`) }}</span><Sensitive :value="i.value" :kind="sensitiveKind(i.kind)" /></li></ul>
        </div>
        <ul class="m-0 grid list-none gap-0.5 p-0 num" data-testid="erase-done"><li v-for="k in doneCounts" :key="k">{{ t(`erase.count_${k}`, { n: fmtNumber(result[k]) }, result[k]) }}</li><li v-if="result.deletions > 0">{{ t('erase.deletionsQueued', { n: fmtNumber(result.deletions) }, result.deletions) }}</li></ul>
      </template>

      <!-- the answer was lost -->
      <template v-else-if="phase === 'unknown'">
        <p class="m-0 text-lg font-bold">{{ t('erase.unknownTitle') }}</p>
        <p class="m-0" role="alert" data-testid="erase-unknown">{{ error }}</p>
      </template>
    </div>

    <template #footer>
      <template v-if="phase === 'preview'">
        <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
        <button type="button" class="btn btn-primary" :disabled="!ready" data-testid="erase-continue" @click="phase = 'confirm'; error = ''">{{ counting ? t('erase.recount') : t('erase.continue') }}</button>
      </template>
      <template v-else-if="phase === 'confirm'">
        <button type="button" class="btn" :disabled="removing" @click="phase = 'preview'">{{ t('erase.back') }}</button>
        <button type="button" class="btn btn-danger" :disabled="removing" data-testid="erase-confirm" @click="remove"><Loader2 v-if="removing" :size="18" class="animate-spin" aria-hidden="true" />{{ removing ? t('erase.removing') : t('erase.confirm') }}</button>
      </template>
      <template v-else-if="phase === 'unknown'">
        <button type="button" class="btn" @click="open = false">{{ t('erase.close') }}</button>
        <button type="button" class="btn btn-primary" data-testid="erase-look-again" @click="lookAgain">{{ t('erase.lookAgain') }}</button>
      </template>
      <button v-else type="button" class="btn btn-primary" data-testid="erase-close" @click="open = false">{{ t('erase.close') }}</button>
    </template>
  </Dialog>
</template>
