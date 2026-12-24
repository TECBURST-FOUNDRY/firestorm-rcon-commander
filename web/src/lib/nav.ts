// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The destinations of the sidebar, the phone's tab bar and its menu. What the account may not use is not offered
// (the server refuses it anyway).
import { computed } from 'vue'
import { FileCog, Fingerprint, MessageSquareWarning, Timer, Gavel, KeyRound, KeySquare, RefreshCw, ScrollText, Server, ShieldAlert, ShieldCheck, UserCheck, Users, UsersRound } from 'lucide-vue-next'
import { useAuth } from '../stores/auth'
import { useModerationAccess } from '../stores/chatReview'
import { RETENTION_PERMS } from './routeGuard'

/** The phone's tab bar holds this many destinations and the Menu tab: more would not fit 375 px with a readable label. */
export const PHONE_TABS = 3

const under = (base: string) => (p: string) => p.startsWith(base)

export function useNav() {
  const auth = useAuth()
  const moderation = useModerationAccess()
  // a login that must still enrol a second factor has the security page and nothing else
  const enrol = computed(() => auth.me?.stage === 'enrol')
  const main = computed(() => enrol.value ? [] : [
    { to: '/', key: 'nav.fleet', icon: Server, match: (p: string) => p === '/' || p.startsWith('/servers'), show: true },
    { to: '/bans', key: 'nav.bans', icon: Gavel, match: under('/bans'), show: auth.canAny('bans.view') },
    // before Updates: the number of messages that wait is what a moderator opens the app for
    { to: '/moderation', key: 'nav.moderation', short: 'nav.moderationShort', icon: MessageSquareWarning, match: under('/moderation'), show: moderation.value },
    { to: '/updates', key: 'nav.updates', icon: RefreshCw, match: under('/updates'), show: auth.canAny('server.update') },
  ].filter((n) => n.show))
  // the phone's tab bar keeps the first PHONE_TABS; the rest are rows at the top of its menu page
  const tabs = computed(() => main.value.slice(0, PHONE_TABS))
  const overflow = computed(() => main.value.slice(PHONE_TABS))
  const account = computed(() => [
    { to: '/account/security', key: 'nav.security', icon: Fingerprint, match: under('/account'), show: true },
    { to: '/tokens', key: 'nav.tokens', icon: KeySquare, match: under('/tokens'), show: !enrol.value },
  ].filter((n) => n.show))
  const admin = computed(() => enrol.value ? [] : [
    { to: '/users', key: 'nav.users', icon: Users, match: under('/users'), show: auth.canGlobal('users.manage') },
    { to: '/roles', key: 'nav.roles', icon: ShieldCheck, match: under('/roles'), show: auth.canGlobal('rbac.manage') },
    { to: '/providers', key: 'nav.providers', icon: KeyRound, match: under('/providers'), show: auth.canGlobal('auth.manage') },
    { to: '/groups', key: 'nav.groups', icon: UsersRound, match: under('/groups'), show: auth.canGlobal('rbac.manage') },
    { to: '/access', key: 'nav.access', icon: UserCheck, match: under('/access'), show: auth.canGlobal('rbac.manage') },
    { to: '/audit', key: 'nav.audit', icon: ScrollText, match: under('/audit'), show: auth.canAny('audit.view') || auth.canEverywhere('audit.view') },
    { to: '/chat-moderation', key: 'nav.chatModeration', icon: ShieldAlert, match: under('/chat-moderation'), show: auth.canGlobal('settings.manage') },
    // the privacy page: the retention (auth.manage) and removing a person's data (players.erase)
    { to: '/retention', key: 'nav.retention', icon: Timer, match: under('/retention'), show: RETENTION_PERMS.some((p) => auth.canGlobal(p)) },
    { to: '/config', key: 'nav.config', icon: FileCog, match: under('/config'), show: auth.canGlobal('auth.manage') },
  ].filter((n) => n.show))
  return { enrol, main, tabs, overflow, account, admin }
}
