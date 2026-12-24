// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Which page an account may open: the rule of the router's guard for the permissions a route names in its `meta`
// (unit tested; the server refuses what the UI hides, too).
import { PERM } from '../stores/auth'

/** The privacy page holds two things: the retention (auth.manage) and removing a person (players.erase). Either one opens it. */
export const RETENTION_PERMS: readonly string[] = [PERM.authManage, PERM.erase]

export interface RouteMeta { global?: string; anyGlobal?: readonly string[]; chatReview?: boolean; any?: string }
interface Holder {
  me: { chatModeration: boolean } | null
  canGlobal(p: string): boolean
  canAny(p: string): boolean
  canEverywhere(p: string): boolean
}

/** '/' when the account may not use the page the route names, else undefined. */
export function accessRedirect(meta: RouteMeta, auth: Holder): string | undefined {
  if (meta.global && !auth.canGlobal(meta.global)) return '/'
  if (meta.anyGlobal && !meta.anyGlobal.some((p) => auth.canGlobal(p))) return '/'
  // the chat moderation page: the feature has a page for the account (switched on, or flagged messages wait) and it may review somewhere
  if (meta.chatReview && !(auth.me?.chatModeration && auth.canAny(PERM.chatReview))) return '/'
  if (meta.any && !auth.canAny(meta.any) && !auth.canEverywhere(meta.any)) return '/'
  return undefined
}
