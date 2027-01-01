// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Where a ban applies: this server, servers with a tag, or all servers. The picker offers only
// what the account may use (GET /api/auth/me `ban`); the server checks it again on every request.
import { computed } from 'vue'
import type { BanReach } from '../api'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'

export interface ReachChoice {
  reach: BanReach
  tags: string[]
}

export function useBanReach() {
  const auth = useAuth()
  const fleet = useFleet()
  const offeredTags = computed(() => auth.me?.ban.tags ?? [])
  const canAll = computed(() => !!auth.me?.ban.all)
  /** The reaches on offer: this server always, tags and all only when allowed. */
  const reaches = computed<BanReach[]>(() => [
    'server',
    ...(offeredTags.value.length ? (['tags'] as const) : []),
    ...(canAll.value ? (['all'] as const) : []),
  ])
  /** Shared bans are the default where allowed: "all our servers" (also servers added later); a tag-scoped account gets "all my servers" = its tags. */
  const defaultChoice = (): ReachChoice =>
    canAll.value
      ? { reach: 'all', tags: [] }
      : offeredTags.value.length
        ? { reach: 'tags', tags: offeredTags.value.map((x) => x.tag) }
        : { reach: 'server', tags: [] }
  const defaultReach = (): BanReach => defaultChoice().reach
  /** The hint under the picker: an all-servers ban never reads "this server only", even with one server. */
  const hint = (c: ReachChoice) => ({
    key: c.reach === 'all' ? 'reach.allHint' : c.reach === 'tags' ? 'reach.tagsHint' : 'players.banScopeOne',
    n: count(c),
  })
  /** How many servers the choice covers right now (tags are live). */
  function count(c: ReachChoice): number {
    if (c.reach === 'server') return 1
    if (c.reach === 'all') return Math.max(1, fleet.all.length)
    return Math.max(1, fleet.all.filter((s) => s.tags.some((t) => c.tags.includes(t))).length)
  }
  const valid = (c: ReachChoice) => c.reach !== 'tags' || c.tags.length > 0
  /** Request fields; serverId only for POST /api/bans (the player ban takes it from the path). */
  const fields = (c: ReachChoice, serverId?: string) => ({
    reach: c.reach,
    serverId: c.reach === 'server' ? serverId : undefined,
    tags: c.reach === 'tags' ? c.tags : undefined,
  })
  return { offeredTags, canAll, reaches, defaultChoice, defaultReach, hint, count, valid, fields }
}
