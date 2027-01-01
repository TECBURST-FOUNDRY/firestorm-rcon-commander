// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The live player list of a server, as the phone's rows and the desktop's table both show it.
import { searchText } from '../i18n/bidi'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Player } from '../api'
import type { TargetPlayer } from '../components/PlayerDialogs.vue'
import { fmtNumber } from './format'
import { useServerPerms } from './perms'
import { fmtKd } from './playerSort'
import { useServer } from './serverContext'
import { isoList } from '../i18n'

export type TeamFilter = 'all' | 'GDI' | 'Nod'

export function usePlayerList() {
  const { t } = useI18n()
  const ctx = useServer()
  const perms = useServerPerms()
  const all = computed(() => ctx.detail.value?.playerList ?? [])
  /** Other names of the players' computers, by id and name (the game reuses ids): asked again when somebody joins or leaves or a hardware id becomes known. */
  const others = ref<Record<string, string[]>>({})
  const who = (p: { id: string; name: string }) => `${p.id}/${p.name}`
  const namesOf = (p: Player) => others.value[who(p)] ?? []
  let asked = 0
  let askTimer: ReturnType<typeof setTimeout> | undefined
  async function askNames(server: string) {
    const mine = ++asked
    const names = new Map(all.value.map((p) => [p.id, who(p)]))
    try {
      const r = await api.otherNames(server)
      if (mine === asked)
        others.value = Object.fromEntries(
          Object.entries(r).flatMap(([id, n]) => (names.has(id) ? [[names.get(id)!, n]] : [])),
        )
    } catch {
      /* a hint only: the next change of the list asks again */
    }
  }
  watch(
    () =>
      [
        ctx.id.value,
        perms.can('history.view')
          ? all.value
              .filter((p) => p.hwid || p.keys?.hwid)
              .map(who)
              .sort()
              .join('|')
          : '',
      ] as const,
    ([server, players], old) => {
      clearTimeout(askTimer)
      if (server !== old?.[0] || !players) {
        asked++
        others.value = {}
      }
      // a map change moves many players at once: one question for all of them
      if (players) askTimer = setTimeout(() => void askNames(server), server === old?.[0] && old[1] ? 1500 : 0)
    },
    { immediate: true },
  )
  onBeforeUnmount(() => {
    clearTimeout(askTimer)
    asked++
  })

  const counts = computed(() => ({
    GDI: all.value.filter((p) => p.team === 'GDI').length,
    Nod: all.value.filter((p) => p.team === 'Nod').length,
  }))
  const stats = (p: Player) =>
    isoList(
      [
        p.team,
        `${fmtNumber(p.score)} ${t('players.pts')}`,
        `${fmtKd(p)} K/D (${p.kills}/${p.deaths})`,
        p.bot ? '' : `${p.ping} ms`,
      ].filter(Boolean),
      ' · ',
    )
  const byId = (id: string) => all.value.find((p) => p.id === id)
  /** The player as the dialogs take her. */
  const target = (p: Player): TargetPlayer => ({
    note: namesOf(p).length ? `${stats(p)} · ${t('find.aliases')} ${isoList(namesOf(p))}` : stats(p),
    bot: p.bot,
    id: p.id,
    name: p.name,
    joinedAt: p.joinedAt,
    team: p.team,
    muted: p.muted,
    admin: p.admin,
    spectator: p.team === 'Spectator',
    hwid: p.hwid,
    steamId: p.steamId,
    uuid: p.uuid,
    ip: p.ip,
    keys: p.keys,
  })
  return { all, counts, namesOf, stats, byId, target }
}
export type PlayerList = ReturnType<typeof usePlayerList>

export const filterPlayers = (list: readonly Player[], q: string, team: TeamFilter) => {
  const n = searchText(q.trim())
  return list.filter((p) => (team === 'all' || p.team === team) && (!n || searchText(p.name).includes(n)))
}
