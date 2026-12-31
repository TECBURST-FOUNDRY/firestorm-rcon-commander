// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import type { ServerConfig, ServerInput } from '../api'

/** The form starts from a copy: what the live detail does later (somebody else saves) must not change what this form compares with. */
export function takeBaseline<T>(v: T | undefined): T | undefined {
  return v === undefined ? undefined : (JSON.parse(JSON.stringify(v)) as T)
}

/** What the account holds: the global-only permissions and the right to update on every server (docs/api.md, POST /servers). */
export interface FormRights { connection: boolean; updateCommand: boolean; tags: boolean; settings: boolean; updateHere: boolean; updateEverywhere: boolean }

/**
 * What the form shows disabled. The server refuses a field the account may not set (403, shown under the name), so the
 * form does not offer it: when adding, the runtime needs `servers.connection`, the update command `servers.update_command`,
 * tags `servers.tags`, the automatic update `server.update` everywhere; when editing, the connection as a whole is
 * `servers.connection`.
 */
export function formLocks(edit: boolean, r: FormRights, tagsManaged = false) {
  return {
    conn: edit && !r.connection, // host, port, password
    runtime: !r.connection, // runtime, unit (a password file is not in the form)
    cmd: !r.updateCommand,
    tags: !r.tags || (edit && tagsManaged),
    settings: edit && !r.settings,
    update: edit ? !r.updateHere : !r.updateEverywhere,
  }
}

export const showTags = (tags: readonly string[]) => tags.join(', ')
/**
 * The tags of the text in the field. A stored tag may hold a comma, the Arabic one too (the API and the configuration file
 * allow it), and roles and bans are bound to its exact text: a text nobody edited is the stored list, and in an edited one a
 * stored tag that still stands there as a whole stays a whole.
 */
export function readTags(text: string, stored: readonly string[] = []): string[] {
  if (text === showTags(stored)) return [...stored]
  const whole = stored.filter((x) => /[,،]/.test(x)).sort((a, b) => b.length - a.length)
  let rest = text.toLowerCase()
  whole.forEach((x, i) => { rest = rest.replace(new RegExp(`(^|[,،])\\s*${x.toLowerCase().replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*(?=$|[,،])`, 'g'), (_, before: string) => `${before}\u0000${i}\u0000`) })
  return [...new Set(rest.split(/[,،]/).map((x) => x.trim()).filter(Boolean).map((x) => { const i = /^\0(\d+)\0$/.exec(x)?.[1]; return i ? whole[+i]! : x }))]
}

/** A PATCH body with only what changed against the baseline: a field sent unchanged is harmless, but one the account may not change must not be sent at all. */
export function serverChanges(cur: ServerConfig, input: ServerInput, lock: ReturnType<typeof formLocks>): Partial<ServerInput> {
  const p: Partial<ServerInput> = {}
  const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
  if (input.name !== cur.name) p.name = input.name
  if (input.gamePort !== cur.gamePort) p.gamePort = input.gamePort
  if (!lock.conn) {
    if (input.host !== cur.host) p.host = input.host
    if (input.rconPort !== cur.rconPort) p.rconPort = input.rconPort
    if (input.password) p.password = input.password
  }
  if (!lock.runtime) {
    if (input.runtime !== cur.runtime) p.runtime = input.runtime
    if (input.unit !== cur.unit) p.unit = input.unit
    if (input.userUnit !== cur.userUnit) p.userUnit = input.userUnit
  }
  if (!lock.cmd && input.updateCommand !== cur.updateCommand) p.updateCommand = input.updateCommand
  if (!lock.update && input.autoUpdateWhenEmpty !== cur.autoUpdateWhenEmpty) p.autoUpdateWhenEmpty = input.autoUpdateWhenEmpty
  if (!lock.tags && !same([...input.tags].sort(), [...cur.tags].sort())) p.tags = input.tags
  return p
}
