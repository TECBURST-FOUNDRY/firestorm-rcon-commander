// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Who is selected and who is open. The address names a player by the game's number, and the game gives that number to the
// next one who joins. So a number alone is never enough: who it was is remembered from the list the user saw, and nobody
// takes over the place of somebody who left. For a reload the browser tab keeps the number and the time of joining
// (sessionStorage): no name, no identifier.
// The other tables use the same rules (lib/tableState.ts): there `joinedAt` is when the ban, the visit or the account began.
import { computed, ref, shallowRef, watch, type Ref } from 'vue'
import { NOTHING, selectionOf, type Selection } from './dataTable'
import { fmtKeys, parseKeys } from './urlState'

export interface Person {
  id: string
  name?: string
  joinedAt?: string | null
}
type People = ReadonlyMap<string, Person>
/** For rows whose id is never given to another one and that have no time of their own (servers). */
export const ONE_FOR_ALL = '2000-01-01T00:00:00Z'

const fold = (s: string) => s.trim().toLowerCase()
/**
 * The same person under the same number? As the API checks it (instance.CheckPlayer): the name, and the time of joining to
 * one second (it moves a little when the commander restarts). Without both times the name has to be known and equal.
 */
export function samePerson(a: Omit<Person, 'id'>, b: Omit<Person, 'id'>): boolean {
  if (a.name !== undefined && b.name !== undefined && fold(a.name) !== fold(b.name)) return false
  const apart = Date.parse(a.joinedAt ?? '') - Date.parse(b.joinedAt ?? '')
  return Number.isNaN(apart) ? a.name !== undefined && b.name !== undefined : Math.abs(apart) <= 1000
}
/** What is known now; the first time of joining stays, so that small steps do not add up. */
const better = (was: Person, now: Person): Person => ({
  id: was.id,
  name: now.name,
  joinedAt: was.joinedAt ?? now.joinedAt,
})

/** Who of them is still the one who was picked. `complete`: the list is live, so who is missing has left. */
export function keepPeople(picked: People, shown: People, complete: boolean): Map<string, Person> {
  const out = new Map<string, Person>()
  for (const [id, was] of picked) {
    const now = shown.get(id)
    if (now ? samePerson(was, now) : !complete) out.set(id, now ? better(was, now) : was)
  }
  return out
}

/* ---- What the tab remembers for a reload ---- */

type Shelf = 'sel' | 'open'
const MAX = 200
const shelfKey = (server: string) => `panel.picked.${server}`
const box = () => {
  try {
    return globalThis.sessionStorage
  } catch {
    return undefined
  }
}
function readAll(server: string): Record<string, unknown> {
  try {
    const v: unknown = JSON.parse(box()?.getItem(shelfKey(server)) ?? '{}')
    return v && typeof v === 'object' ? (v as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}
export function recall(server: string, shelf: Shelf): Map<string, Person> {
  const v = readAll(server)[shelf]
  return new Map(
    Object.entries(v && typeof v === 'object' ? v : {}).flatMap(([id, at]) =>
      typeof at === 'string' || at === null ? [[id, { id, joinedAt: at }] as const] : [],
    ),
  )
}
/** Without a time of joining the number is kept as "somebody was here": after a reload nobody can prove to be that one. */
export function remember(server: string, shelf: Shelf, people: People) {
  const known = [...people.values()].map((p) => [p.id, p.joinedAt || null] as const).slice(-MAX)
  try {
    box()?.setItem(shelfKey(server), JSON.stringify({ ...readAll(server), [shelf]: Object.fromEntries(known) }))
  } catch {
    /* private mode: a reload forgets */
  }
}

/* ---- The selection ---- */

interface Source {
  server: Readonly<Ref<string>>
  /** the list as it is shown, live or not */
  players: Readonly<Ref<readonly Person[]>>
  /** it is live: who is missing has left. An empty list says nothing: it is that while the page loads, too. */
  complete: Readonly<Ref<boolean>>
}
const byNumber = (list: readonly Person[]) =>
  new Map(list.map((p) => [p.id, { id: p.id, name: p.name, joinedAt: p.joinedAt }]))

/**
 * The address says who is selected only when the page opens (or another server is shown), and only for those the tab
 * remembers. After that the selection is what the user made it: "back" does not bring an old one back, the address follows.
 */
export function usePickedPlayers(
  src: Source & {
    address: () => string
    write: (sel: string | undefined) => void
    /** what a key looks like, when it is not a player's number */ form?: RegExp
  },
) {
  const selection = ref<Selection>(NOTHING)
  let known = new Map<string, Person>()
  const publish = () => {
    const now = fmtKeys(selection.value.ids, src.form)
    if (fmtKeys(parseKeys(src.address(), src.form), src.form) !== now) src.write(now || undefined)
  }
  function apply(s: Selection) {
    selection.value = {
      ids: new Set([...s.ids].filter((id) => known.has(id))),
      anchor: s.anchor,
      base: new Set([...s.base].filter((id) => known.has(id))),
    }
    remember(src.server.value, 'sel', known)
    publish()
  }
  function open() {
    const memory = recall(src.server.value, 'sel')
    known = new Map(parseKeys(src.address(), src.form).flatMap((id) => (memory.has(id) ? [[id, memory.get(id)!]] : [])))
    apply(selectionOf(known.keys()))
  }
  /** Who is new in the selection is the one the list shows at this moment, whether the stream runs or not. */
  function set(s: Selection) {
    const shown = byNumber(src.players.value)
    known = new Map(
      [...s.ids].flatMap((id) => {
        const p = (selection.value.ids.has(id) ? known.get(id) : undefined) ?? shown.get(id)
        return p ? [[id, p]] : []
      }),
    )
    apply(s)
  }
  function check() {
    if (!known.size) return
    const kept = keepPeople(known, byNumber(src.players.value), src.complete.value && src.players.value.length > 0)
    const gone = kept.size !== known.size
    known = kept
    if (gone)
      apply({
        ...selection.value,
        anchor: selection.value.anchor !== null && kept.has(selection.value.anchor) ? selection.value.anchor : null,
      })
    else remember(src.server.value, 'sel', known)
  }
  open()
  watch(src.server, open, { flush: 'sync' })
  watch([src.players, src.complete], check, { immediate: true })
  watch(src.address, publish)
  const isPicked = (p: Person) => {
    const was = selection.value.ids.has(p.id) ? known.get(p.id) : undefined
    return !!was && samePerson(was, p)
  }
  return { selection, set, isPicked }
}

/* ---- The open player ---- */

/**
 * The player whose details are open: not the next one who gets the number. A link to a number the tab knows nothing about is
 * taken as it stands (that is what a link from a colleague is); from then on it means that person.
 */
export function useOpenPlayer<P extends Person>(src: {
  server: Readonly<Ref<string>>
  players: Readonly<Ref<readonly P[]>>
  id: Readonly<Ref<string>>
}) {
  const known = shallowRef<Map<string, Person>>(recall(src.server.value, 'open'))
  if (meant?.server === src.server.value) known.value.set(meant.p.id, meant.p)
  meant = null
  watch(
    src.server,
    (s) => {
      known.value = recall(s, 'open')
    },
    { flush: 'sync' },
  )
  /** Before it is opened: this number means this person now. */
  function choose(p: Person) {
    const next = new Map(known.value)
    next.delete(p.id) // to the end: the oldest are forgotten first
    known.value = next.set(p.id, { id: p.id, name: p.name, joinedAt: p.joinedAt })
    remember(src.server.value, 'open', known.value)
  }
  const live = computed(() => (src.id.value ? src.players.value.find((p) => p.id === src.id.value) : undefined))
  const player = computed(() => {
    const p = live.value
    const was = p && known.value.get(p.id)
    return p && (!was || samePerson(was, p)) ? p : undefined
  })
  watch(
    player,
    (p) => {
      if (!p) return
      const was = known.value.get(p.id)
      if (!was) choose(p)
      else if (was.name !== p.name || (!was.joinedAt && p.joinedAt)) choose(better(was, p))
    },
    { immediate: true },
  )
  const name = computed(() => player.value?.name ?? known.value.get(src.id.value)?.name)
  return { player, name, choose }
}

let meant: { server: string; p: Person } | null = null
/** Another page is about to open the details of this player (the chat): whoever had the number before is not meant. */
export function rememberOpened(server: string, p: Person) {
  meant = { server, p: { id: p.id, name: p.name, joinedAt: p.joinedAt } } // the page itself need not go by what the tab keeps
  const people = recall(server, 'open')
  people.delete(p.id)
  remember(server, 'open', people.set(p.id, p))
}
