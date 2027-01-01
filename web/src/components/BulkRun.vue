<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts" generic="T">
// One action for several rows, whatever they are: asks once with their number and names (the slot adds what else has to be
// said or typed), sends one request per row (lib/bulk.ts), can be stopped, and names the ones it failed for.
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import MaskedText from './MaskedText.vue'
import { errorMessage, isoList } from '../i18n'
import { bidiSafe } from '../i18n/bidi'
import { heldEnter, secondClick } from '../lib/bulk'
import { useBulkRun } from '../lib/bulkRun'
import { Refused } from '../lib/playerActions'
import { useToasts } from '../stores/toast'

const props = withDefaults(
  defineProps<{
    /** the action and the number of rows; it is the name of the button too */
    title: string
    /** for whom it is, as they were when the dialog opened: the list moves on meanwhile, the server checks each of them */
    targets: readonly T[]
    nameOf: (x: T) => string
    /** called once before the first request, so that everything typed is the same for all */
    sender: () => (x: T, stopped: () => boolean) => Promise<unknown>
    /** not asked for the selection: `settled` is not told */
    single?: boolean
    ready?: boolean
    danger?: boolean
    /** the wide dialog of a ban */
    ban?: boolean
    /** called with the end of the run, also when its page is gone by then (an event would not arrive) */
    after?: () => unknown
    /** "Failed for 2 players:", "Stopped: nothing was sent for 3 players." */
    failedText?: (n: number) => string
    unsentText?: (n: number) => string
  }>(),
  { ready: true },
)
/** `settled`: the ones it worked for, once at the end. */
const emit = defineEmits<{ settled: [ok: T[]]; closed: [] }>()
const { t } = useI18n()
const toasts = useToasts()

const failed = (n: number) => props.failedText?.(n) ?? t('bulk.failedN', { n })
const unsent = (n: number) => props.unsentText?.(n) ?? t('bulk.notSentN', { n })
const why = (e: unknown) => (e instanceof Refused ? e.message : errorMessage(e))
const { phase, done, result, can, open, ask, go, stopped, stop } = useBulkRun<T>({
  action: () => props,
  words: { done: (n, total) => t('bulk.done', { n, total }), failed, unsent, why },
  tell: (kind, text, detail) => toasts[kind](text, detail),
  settled: (ok) => emit('settled', ok),
  closed: () => emit('closed'),
})
/** What the command itself said (systemctl, for example). */
const output = (e: unknown) => (e as { params?: { output?: string } } | null)?.params?.output?.trim() ?? ''
/**
 * A double click on the button that starts it: the dialog is smaller by then, and the second click would hit Stop, Close or
 * the backdrop. One on the entry of a menu that opens it: the button that starts it may lie right there.
 */
const onSecondClick = (e: MouseEvent) => {
  if (secondClick(e) || (phase.value !== 'ask' && e.detail > 1)) {
    e.preventDefault()
    e.stopImmediatePropagation()
  }
}
defineExpose({ ask, running: () => phase.value === 'run' })
</script>

<template>
  <Dialog
    v-model="open"
    :title="title"
    :ban="ban"
    @keydown.capture="heldEnter($event) && $event.preventDefault()"
    @click.capture="onSecondClick"
  >
    <div class="flex flex-col gap-4" data-testid="bulk-dialog">
      <template v-if="phase === 'ask'">
        <p class="m-0 max-h-[7.5em] overflow-y-auto font-semibold [overflow-wrap:anywhere]" data-testid="bulk-names">
          {{ isoList(targets.map(nameOf)) }}
        </p>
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
          <ul class="m-0 mt-1 list-none p-0">
            <li v-for="(f, i) in result.failed" :key="i" class="border-t border-border py-1.5 [overflow-wrap:anywhere]">
              <strong dir="auto">{{ bidiSafe(nameOf(f.target)) }}</strong><span class="block text-muted"
                ><MaskedText :text="why(f.error)" /></span
              ><span
                v-if="output(f.error)"
                class="mono mt-1 block max-h-[9em] overflow-y-auto whitespace-pre-wrap text-muted"
                data-testid="bulk-output"
                ><MaskedText :text="output(f.error)"
              /></span>
            </li>
          </ul>
        </div>
      </div>
    </div>
    <template #footer>
      <template v-if="phase === 'ask'">
        <button type="button" class="btn" @click="open = false">{{ t('common.cancel') }}</button>
        <button
          type="submit"
          form="bulk-form"
          class="btn"
          :class="danger ? 'btn-danger' : 'btn-primary'"
          :disabled="!can"
          data-testid="bulk-go"
        >
          {{ bidiSafe(title) }}
        </button>
      </template>
      <!-- at the other end than the button that started it -->
      <button
        v-else-if="phase === 'run'"
        type="button"
        class="btn me-auto"
        :disabled="stopped"
        data-testid="bulk-stop"
        @click="stop"
      >
        {{ t('bulk.stop') }}
      </button>
      <button v-else type="button" class="btn" @click="open = false">{{ t('common.close') }}</button>
    </template>
  </Dialog>
</template>
