<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts" generic="T">
// One action for several rows, whatever they are: asks once with their number and names (the slot adds what else has to be
// said or typed), sends one request per row (lib/bulk.ts), can be stopped, and names the ones it failed for.
import { computed, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import MaskedText from './MaskedText.vue'
import { errorMessage } from '../i18n'
import { bulkEnd, closeJob, heldEnter, runBulk, secondClick, type BulkJob, type BulkResult } from '../lib/bulk'
import { Refused } from '../lib/playerActions'
import { useToasts } from '../stores/toast'

const props = withDefaults(defineProps<{
  /** the action and the number of rows; it is the name of the button too */
  title: string
  /** for whom it is, as they were when the dialog opened: the list moves on meanwhile, the server checks each of them */
  targets: readonly T[]
  nameOf: (x: T) => string
  /** called once before the first request, so that everything typed is the same for all */
  sender: () => (x: T) => Promise<unknown>
  ready?: boolean
  danger?: boolean
  /** the wide dialog of a ban */
  ban?: boolean
  /** called with the end of the run, also when its page is gone by then (an event would not arrive) */
  after?: () => unknown
  /** "Failed for 2 players:", "Stopped: nothing was sent for 3 players." */
  failedText?: (n: number) => string
  unsentText?: (n: number) => string
}>(), { ready: true })
/** `settled`: the ones it worked for, once at the end. */
const emit = defineEmits<{ settled: [ok: T[]]; closed: [] }>()
const { t } = useI18n()
const toasts = useToasts()

const phase = ref<'ask' | 'run' | 'end' | null>(null)
const done = ref(0)
const result = shallowRef<BulkResult<T>>({ ok: [], failed: [], unsent: [] })
const job = shallowRef<BulkJob | null>(null)
const stopped = computed(() => !!job.value?.stopped)
const can = computed(() => props.targets.length > 0 && props.ready)
const failed = (n: number) => props.failedText?.(n) ?? t('bulk.failedN', { n })
const unsent = (n: number) => props.unsentText?.(n) ?? t('bulk.notSentN', { n })
// the page is left or the window became narrow: nothing goes on unseen, and how far it came is told
onBeforeUnmount(() => { if (job.value) { job.value.stopped = true; job.value.hidden = true } })

/** Opens the question. The page sets the targets before; not while a run is on. */
function ask() {
  if (phase.value === 'run') return
  done.value = 0
  result.value = { ok: [], failed: [], unsent: [] }
  phase.value = 'ask'
}
async function go() {
  if (!can.value || phase.value !== 'ask') return
  const send = props.sender()
  const list = [...props.targets]
  const name = props.title
  const { nameOf, after } = props
  const me: BulkJob = job.value = reactive({ stopped: false, hidden: false })
  phase.value = 'run'
  const r = await runBulk(list, send, (n) => { if (job.value === me) done.value = n }, () => me.stopped)
  emit('settled', r.ok)
  void after?.()
  const sum = `${name}. ${t('bulk.done', { n: r.ok.length, total: list.length })}`
  const end = bulkEnd(r, me.hidden)
  if (end === 'show') { result.value = r; phase.value = 'end'; return }
  if (end === 'ok') { toasts.ok(sum); phase.value = null; return }
  // the dialog is gone, and may be open for something else by now
  toasts.info(r.unsent.length ? `${sum} ${unsent(r.unsent.length)}` : sum, r.failed.length ? `${failed(r.failed.length)} ${r.failed.map((f) => nameOf(f.target)).join(', ')}` : undefined)
}
const why = (e: unknown) => (e instanceof Refused ? e.message : errorMessage(e))
/** Closing while it runs stops it, and the result is shown. Closing again does not wait for the request on its way: a message tells the end. */
const open = computed({ get: () => phase.value !== null, set: (v) => { if (v) return; if (phase.value === 'run' && job.value) { closeJob(job.value); if (!job.value.hidden) return } phase.value = null } })
/**
 * A double click on the button that starts it: the dialog is smaller by then, and the second click would hit Stop, Close or
 * the backdrop. One on the entry of a menu that opens it: the button that starts it may lie right there.
 */
const onSecondClick = (e: MouseEvent) => { if (secondClick(e) || (phase.value !== 'ask' && e.detail > 1)) { e.preventDefault(); e.stopImmediatePropagation() } }
watch(phase, (v) => { if (v === null) emit('closed') })
defineExpose({ ask, running: () => phase.value === 'run' })
</script>

<template>
  <Dialog v-model="open" :title="title" :ban="ban" @keydown.capture="heldEnter($event) && $event.preventDefault()" @click.capture="onSecondClick">
    <div class="flex flex-col gap-4" data-testid="bulk-dialog">
      <template v-if="phase === 'ask'">
        <p class="m-0 max-h-[7.5em] overflow-y-auto font-semibold [overflow-wrap:anywhere]" data-testid="bulk-names">{{ targets.map(nameOf).join(', ') }}</p>
        <slot name="before" />
        <form id="bulk-form" class="flex flex-col gap-4 empty:hidden" @submit.prevent="go"><slot name="fields" /></form>
        <slot name="after" />
      </template>
      <div v-else-if="phase === 'run'" class="flex flex-col gap-2">
        <p class="num m-0 font-semibold" role="status">{{ t('bulk.progress', { done, n: targets.length }) }}</p>
        <progress class="h-2 w-full accent-[var(--accent)]" :value="done" :max="targets.length" :aria-label="title" />
      </div>
      <div v-else class="flex flex-col gap-3" data-testid="bulk-result">
        <p class="m-0" role="status">{{ t('bulk.done', { n: result.ok.length, total: targets.length }) }}</p>
        <p v-if="result.unsent.length" class="m-0">{{ unsent(result.unsent.length) }}</p>
        <div v-if="result.failed.length" role="alert">
          <p class="m-0 font-semibold text-danger-text">{{ failed(result.failed.length) }}</p>
          <ul class="m-0 mt-1 list-none p-0"><li v-for="(f, i) in result.failed" :key="i" class="border-t border-border py-1.5 [overflow-wrap:anywhere]"><strong>{{ nameOf(f.target) }}</strong><span class="block text-muted"><MaskedText :text="why(f.error)" /></span></li></ul>
        </div>
      </div>
    </div>
    <template #footer>
      <template v-if="phase === 'ask'">
        <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
        <button type="submit" form="bulk-form" class="btn" :class="danger ? 'btn-danger' : 'btn-primary'" :disabled="!can" data-testid="bulk-go">{{ title }}</button>
      </template>
      <!-- at the other end than the button that started it -->
      <button v-else-if="phase === 'run'" type="button" class="btn me-auto" :disabled="stopped" data-testid="bulk-stop" @click="job && (job.stopped = true)">{{ t('bulk.stop') }}</button>
      <button v-else type="button" class="btn" @click="open = false">{{ t('common.close') }}</button>
    </template>
  </Dialog>
</template>
