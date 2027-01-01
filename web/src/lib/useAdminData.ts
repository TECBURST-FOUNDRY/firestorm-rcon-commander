// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { ref } from 'vue'
import { api, type AccessTargets, type Role, type CatalogueEntry } from '../api'
import { useAuth, PERM } from '../stores/auth'
import { isoList } from '../i18n'

/** Roles and scope targets, for views that add bindings. Needs rbac.manage; without it they stay empty. */
export function useAccessData() {
  const auth = useAuth()
  const roles = ref<Role[]>([])
  const catalogue = ref<CatalogueEntry[]>([])
  const targets = ref<AccessTargets>({ servers: [], tags: [], users: [] })
  const canBind = auth.canGlobal(PERM.rbacManage)
  async function load() {
    if (!canBind) return
    const [r, t] = await Promise.all([api.roles(), api.accessTargets()])
    roles.value = r.roles
    catalogue.value = r.catalogue
    targets.value = t
  }
  return { roles, catalogue, targets, canBind, load }
}

/** "Moderator: #eu, #us" for a binding: the role and where it applies. */
export const scopeText = (
  s: { kind: string; servers?: string[]; tags?: string[] },
  names: (id: string) => string,
  all: string,
  kindLabel?: (kind: string) => string,
) => {
  // a reader without rbac.manage gets the scope kind only (no server ids or tags): say the kind
  if (kindLabel && s.kind !== 'all' && (s.kind === 'servers' ? s.servers : s.tags) === undefined)
    return kindLabel(s.kind)
  return s.kind === 'all'
    ? all
    : s.kind === 'servers'
      ? isoList((s.servers ?? []).map(names))
      : isoList((s.tags ?? []).map((x) => `#${x}`))
}
