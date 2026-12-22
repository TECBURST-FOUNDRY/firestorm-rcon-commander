// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { computed } from 'vue'
import { useAuth } from '../stores/auth'
import { useServer } from './serverContext'

/** Permission checks for the server of the current view. The server enforces; this only hides what cannot work. */
export function useServerPerms() {
  const auth = useAuth()
  const ctx = useServer()
  const can = (perm: string) => auth.can(perm, ctx.id.value)
  return { can, sees: computed(() => can('players.view_identifiers')) }
}
