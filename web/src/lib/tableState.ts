// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// What the desktop tables of players, bans, accounts, audit entries, visits and servers have in common (components/ListTable.vue):
// the search text, the open row and the pages of a list the server cuts. All of it stands in the address, without any
// identifier (lib/urlState.ts).
import { computed, onScopeDispose, ref, shallowRef, watch, type Ref } from 'vue'
import { useRoute } from 'vue-router'
import type { Paged } from '../api'
import { errorMessage } from '../i18n'
import { offsetOf, pageAfterLoad, parsePage } from './paging'
import { useOpenPlayer, type Person } from './pickedPlayers'
import { one, parseKey, shareable, type Patch, type useQueryWriter } from './urlState'
import { usePaging } from './usePaging'

export type Write = ReturnType<typeof useQueryWriter>

/** A row with what makes it the one it is: its id and when it began, never its place in the list. */
export interface Entry<T> extends Person {
  of: T
}

/** Another search or filter is another list: its first page, and nothing open. */
export const NEW_LIST = { page: undefined, open: undefined } as const

/**
 * False from the moment another page is on its way: the address is that page's already, while this one is still shown. The
 * watchers below would take it for a cleared filter.
 */
function useStillHere() {
  const route = useRoute()
  let mine = route.path // the tabs of a server share one route record, and so do two servers
  return {
    here: () => route.path === mine,
    moved: () => {
      mine = route.path
    },
  }
}

/**
 * `stays` of a table that stands under these tabs of a server and stays when another server is shown. That one is another list
 * whatever its tab: for a tab the account may not see, the view shows this table too.
 */
export function useServerAddress(...tabs: string[]) {
  const route = useRoute()
  let server = route.params.id
  return () => {
    const other = route.params.id !== server
    server = route.params.id
    return !!server && (other || tabs.includes(String(route.params.tab ?? '')))
  }
}

/**
 * The search. `q` is what the field shows, `needle` what is searched for (a moment after typing). The address gets it only
 * when `safe` leaves it as it is. A link may bring any text (a player's name with digits, from the chat): it is searched
 * for, and what may not stand in the address is taken out of it.
 */
export function useSearchText(
  write: Write,
  o: {
    key?: string
    wait?: number
    safe?: (text: string) => string
    /** what a new search takes out of the address */ reset?: Patch
    /** what is searched for already, whatever the address says */ start?: string
    /** what of a text in the address is taken; everything if left out */ take?: (text: string) => string
    /** says of another address whether it still shows this table, with another list (the players of another server) or under another path */ stays?: () => boolean
  } = {},
) {
  const { key = 'q', wait = 250, safe = shareable, reset = NEW_LIST, take = (text) => text } = o
  const route = useRoute()
  const { here, moved } = useStillHere()
  const q = ref('')
  const needle = ref('')
  let typing: ReturnType<typeof setTimeout> | undefined
  const publish = () => {
    if (safe(q.value) !== one(route.query[key])) write({ [key]: safe(q.value) || undefined })
  }
  /** After the page was drawn: if this table is gone with it, the address belongs to what came. */
  const due = ref(0)
  const publishSoon = () => {
    due.value++
  }
  watch(due, publish, { flush: 'post' })
  function put(text: string) {
    clearTimeout(typing)
    typing = undefined
    q.value = text
    needle.value = text.trim()
  }
  function commit() {
    typing = undefined
    if (needle.value === q.value.trim()) {
      if (here() && safe(q.value) !== one(route.query[key])) write({ [key]: safe(q.value) || undefined, ...reset })
      return
    } // "back" took it out of the address meanwhile
    needle.value = q.value.trim()
    write({ [key]: safe(q.value) || undefined, ...reset })
  }
  function onInput() {
    clearTimeout(typing)
    typing = setTimeout(commit, wait)
  }
  function clear() {
    put('')
    write({ [key]: undefined, ...reset })
  }
  const linked = () => take(one(route.query[key]))
  put(o.start ?? linked())
  publish()
  // at once: until then the text of the list before would pick rows of the new one
  if (o.stays)
    watch(
      () => route.path,
      () => {
        if (o.stays!()) {
          moved()
          put(linked())
          publishSoon()
        }
      },
      { flush: 'sync' },
    )
  watch(
    () => one(route.query[key]),
    (v) => {
      if (!here() || typing || v === safe(q.value)) return
      put(take(v))
      publishSoon()
    },
  )
  onScopeDispose(() => clearTimeout(typing))
  return { q, needle, onInput, clear, publish }
}

/** The table and the panel beside it, as far as the focus goes. */
export interface TableBox {
  focusRow: (key?: string | null) => void
  showRow: (key: string) => void
}

/**
 * The open row. It is the one it was opened for, whatever the list does; when it is not in the list, nothing takes its place.
 * `entries`: all rows known; `shown`: those in the table. `toPage` goes to the page of a row, for a list the page itself cuts.
 */
export function useOpenRow<T>(o: {
  scope: Readonly<Ref<string>>
  entries: Readonly<Ref<readonly Entry<T>[]>>
  shown: Readonly<Ref<readonly Entry<T>[]>>
  toPage?: (id: string) => void
  /** its name in the address */ key?: string
  form: RegExp
  write: Write
  table: Readonly<Ref<TableBox | undefined>>
  pane: Readonly<Ref<{ focus: () => void } | undefined>>
}) {
  const { key = 'open' } = o
  const route = useRoute()
  const openId = computed(() => parseKey(route.query[key], o.form))
  const isShown = (id: string) => o.shown.value.some((e) => e.id === id)
  const { player: opened, name, choose } = useOpenPlayer({ server: o.scope, players: o.entries, id: openId })
  let mine = ''
  watch(
    o.scope,
    () => {
      mine = ''
    },
    { flush: 'sync' },
  ) // the same id is another row there
  async function waitFor(ok: () => boolean) {
    for (let i = 0; i < 20 && !ok(); i++) await new Promise((r) => setTimeout(r, 10))
  }
  function open(e: Entry<T>, focus: boolean) {
    mine = e.id
    choose(e)
    // the first one is a step ("back" closes it), going on to the next one is not
    o.write({ [key]: e.id }, { push: !openId.value })
    if (focus) void waitFor(() => !!o.pane.value && openId.value === e.id).then(() => o.pane.value?.focus())
  }
  function close() {
    const id = openId.value
    o.write({ [key]: undefined })
    o.table.value?.focusRow(isShown(id) ? id : undefined)
  }
  // from a link or a reload: bring it into sight
  watch(
    [openId, opened],
    ([id, e]) => {
      if (!id) {
        mine = ''
        return
      }
      if (!e || mine === id) return
      mine = id
      o.toPage?.(id)
      void waitFor(() => !!o.table.value && isShown(id)).then(() => {
        if (isShown(id)) o.table.value?.showRow(id)
      })
    },
    { immediate: true, flush: 'post' },
  )
  return { openId, opened, /** kept after the row is gone, if its entry had one */ name, open, close }
}

/**
 * A list the server searches, sorts and cuts into pages. `args`: what is asked for, null while nothing may be asked. Only
 * the answer to the last question counts, and a failed one leaves the rows that are shown.
 */
export function usePagedList<T, A extends object, X = unknown>(o: {
  args: () => A | null
  fetch: (a: A, page: { limit: number; offset: number }) => Promise<Paged<T> & X>
  onLoad?: (r: Paged<T> & X) => void
  write: Write
}) {
  const route = useRoute()
  const { here } = useStillHere()
  const { size } = usePaging()
  const page = computed(() => parsePage(route.query.page))
  const rows = shallowRef<T[] | null>(null)
  const total = ref(0)
  const error = ref('')
  const busy = ref(false)
  /** Which page the rows are: while another one loads, and when that failed, it is not the one in the address. */
  const loaded = ref({ page: page.value, size: size.value })
  let run = 0
  let gone = false
  async function load() {
    if (gone) return // an action ended after the page was left: the address belongs to another one
    const a = o.args()
    const mine = ++run
    if (!a) {
      busy.value = false
      return
    }
    busy.value = true
    error.value = ''
    const at = { page: page.value, size: size.value }
    try {
      const r = await o.fetch(a, { limit: at.size, offset: offsetOf(at.page, at.size) })
      if (mine !== run) return
      const fix = pageAfterLoad(at.page, r.total, at.size, r.items.length)
      if (fix !== null) return void o.write({ page: fix > 1 ? String(fix) : undefined }) // the list got shorter: the new page loads itself
      rows.value = r.items
      total.value = r.total
      loaded.value = at
      o.onLoad?.(r)
    } catch (e) {
      if (mine === run) error.value = errorMessage(e)
    } finally {
      if (mine === run) busy.value = false
    }
  }
  watch(
    () => (here() ? JSON.stringify([o.args(), page.value, size.value]) : null),
    (v) => {
      if (v !== null) void load()
    },
    { immediate: true },
  )
  onScopeDispose(() => {
    gone = true
    run++
  })
  return {
    rows,
    total,
    error,
    busy,
    load,
    /** The rows are not what is asked for: others are on their way, that failed, or it may not be asked at all. */
    stale: computed(() => busy.value || !!error.value || o.args() === null),
    /** for the pager: it tells which rows are shown */
    paging: computed(() => ({ ...loaded.value, total: total.value })),
    // the same page again: it failed
    setPage: (n: number) =>
      n === page.value ? void load() : o.write({ ...NEW_LIST, page: n > 1 ? String(n) : undefined }, { push: true }),
    setSize: (n: number) => {
      size.value = n
      o.write({ ...NEW_LIST })
    },
  }
}
