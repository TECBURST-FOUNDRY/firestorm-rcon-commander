// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The destinations of the sidebar, the phone's tab bar and its menu. What the account may not use is not offered
// (the server refuses it anyway).
import { computed } from 'vue'
import {
  FileCog,
  Fingerprint,
  Timer,
  Gavel,
  KeyRound,
  KeySquare,
  RefreshCw,
  ScrollText,
  Server,
  ShieldCheck,
  UserCheck,
  Users,
  UsersRound,
} from 'lucide-vue-next'
import { useAuth } from '../stores/auth'

const under = (base: string) => (p: string) => p.startsWith(base)

export function useNav() {
  const auth = useAuth()
  // a login that must still enrol a second factor has the security page and nothing else
  const enrol = computed(() => auth.me?.stage === 'enrol')
  const main = computed(() =>
    enrol.value
      ? []
      : [
          {
            to: '/',
            key: 'nav.fleet',
            icon: Server,
            match: (p: string) => p === '/' || p.startsWith('/servers'),
            show: true,
          },
          { to: '/bans', key: 'nav.bans', icon: Gavel, match: under('/bans'), show: auth.canAny('bans.view') },
          {
            to: '/updates',
            key: 'nav.updates',
            icon: RefreshCw,
            match: under('/updates'),
            show: auth.canAny('server.update'),
          },
        ].filter((n) => n.show),
  )
  const account = computed(() =>
    [
      { to: '/account/security', key: 'nav.security', icon: Fingerprint, match: under('/account'), show: true },
      { to: '/tokens', key: 'nav.tokens', icon: KeySquare, match: under('/tokens'), show: !enrol.value },
    ].filter((n) => n.show),
  )
  const admin = computed(() =>
    enrol.value
      ? []
      : [
          { to: '/users', key: 'nav.users', icon: Users, match: under('/users'), show: auth.canGlobal('users.manage') },
          {
            to: '/roles',
            key: 'nav.roles',
            icon: ShieldCheck,
            match: under('/roles'),
            show: auth.canGlobal('rbac.manage'),
          },
          {
            to: '/providers',
            key: 'nav.providers',
            icon: KeyRound,
            match: under('/providers'),
            show: auth.canGlobal('auth.manage'),
          },
          {
            to: '/groups',
            key: 'nav.groups',
            icon: UsersRound,
            match: under('/groups'),
            show: auth.canGlobal('rbac.manage'),
          },
          {
            to: '/access',
            key: 'nav.access',
            icon: UserCheck,
            match: under('/access'),
            show: auth.canGlobal('rbac.manage'),
          },
          {
            to: '/audit',
            key: 'nav.audit',
            icon: ScrollText,
            match: under('/audit'),
            show: auth.canAny('audit.view') || auth.canEverywhere('audit.view'),
          },
          {
            to: '/retention',
            key: 'nav.retention',
            icon: Timer,
            match: under('/retention'),
            show: auth.canGlobal('auth.manage'),
          },
          {
            to: '/config',
            key: 'nav.config',
            icon: FileCog,
            match: under('/config'),
            show: auth.canGlobal('auth.manage'),
          },
        ].filter((n) => n.show),
  )
  return { enrol, main, account, admin }
}
