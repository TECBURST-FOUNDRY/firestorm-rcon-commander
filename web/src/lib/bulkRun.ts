// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// One action for several rows as the user sees it: asked, running, ended (components/BulkRun.vue draws it).
import { computed, onScopeDispose, reactive, ref, shallowRef, watch } from 'vue'
import { bulkEnd, closeJob, runBulk, type BulkJob, type BulkResult } from './bulk'
import { isoList } from '../i18n'

export interface BulkAction<T> {
  title: string
  targets: readonly T[]
  ready: boolean
  nameOf: (x: T) => string
  /** called once before the first request, so that everything typed is the same for all */
  sender: () => (x: T, stopped: () => boolean) => Promise<unknown>
  /** not asked for the selection: it stays as it is */
  single?: boolean
  /** called with the end of the run, also when its page is gone by then (an event would not arrive) */
  after?: () => unknown
}
export interface BulkWords {
  done: (ok: number, total: number) => string
  failed: (n: number) => string
  unsent: (n: number) => string
  why: (e: unknown) => string
}

export function useBulkRun<T>(o: {
  action: () => BulkAction<T>
  words: BulkWords
  tell: (kind: 'ok' | 'info', text: string, detail?: string) => void
  settled: (ok: T[]) => void
  closed: () => void
}) {
  const phase = ref<'ask' | 'run' | 'end' | null>(null)
  const done = ref(0)
  const result = shallowRef<BulkResult<T>>({ ok: [], failed: [], unsent: [] })
  const job = shallowRef<BulkJob | null>(null)
  const can = computed(() => o.action().targets.length > 0 && o.action().ready)
  // the page is left or the window became narrow: nothing goes on unseen, and how far it came is told
  onScopeDispose(() => {
    if (job.value) {
      job.value.stopped = true
      job.value.hidden = true
    }
  })

  /** Opens the question. The page sets the targets before; not while a run is on. */
  function ask() {
    if (phase.value === 'run') return
    done.value = 0
    result.value = { ok: [], failed: [], unsent: [] }
    phase.value = 'ask'
  }
  async function go() {
    if (!can.value || phase.value !== 'ask') return
    const { title, nameOf, after, sender, targets, single } = o.action()
    const send = sender()
    const list = [...targets]
    const me: BulkJob = (job.value = reactive({ stopped: false, hidden: false }))
    phase.value = 'run'
    const r = await runBulk(
      list,
      send,
      (n) => {
        if (job.value === me) done.value = n
      },
      () => me.stopped,
    )
    if (!single) o.settled(r.ok)
    void after?.()
    const sum = `${title}. ${o.words.done(r.ok.length, list.length)}`
    const end = bulkEnd(r, me.hidden)
    if (end === 'show') {
      result.value = r
      phase.value = 'end'
      return
    }
    if (end === 'ok') {
      o.tell('ok', sum)
      phase.value = null
      return
    }
    // the dialog is gone, and may be open for something else by now
    o.tell(
      'info',
      r.unsent.length ? `${sum} ${o.words.unsent(r.unsent.length)}` : sum,
      r.failed.length
        ? `${o.words.failed(r.failed.length)} ${isoList(r.failed.map((f) => nameOf(f.target)))}${r.failed.length === 1 ? `: ${o.words.why(r.failed[0]!.error)}` : ''}`
        : undefined,
    )
  }
  /** Closing while it runs stops it, and the result is shown. Closing again does not wait for the request on its way: a message tells the end. */
  const open = computed({
    get: () => phase.value !== null,
    set: (v) => {
      if (v) return
      if (phase.value === 'run' && job.value) {
        closeJob(job.value)
        if (!job.value.hidden) return
      }
      phase.value = null
    },
  })
  watch(phase, (v) => {
    if (v === null) o.closed()
  })
  return {
    phase,
    done,
    result,
    can,
    open,
    ask,
    go,
    stopped: computed(() => !!job.value?.stopped),
    stop: () => {
      if (job.value) job.value.stopped = true
    },
  }
}
