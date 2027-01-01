// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, onUnauthorized, ApiError } from '../api'
import type { AuthMe, LoginOutcome } from '../api'
import { clearSessionData } from '../lib/sessionData'
import { i18n } from '../i18n'
import { useToasts } from './toast'

/** Permission names (docs/api.md, spec "Model"); the server enforces them, the UI only hides. */
export const PERM = {
  serversView: 'servers.view',
  logView: 'log.view',
  historyView: 'history.view',
  identifiers: 'players.view_identifiers',
  kick: 'players.kick',
  ban: 'players.ban',
  mute: 'players.mute',
  message: 'players.message',
  manage: 'players.manage',
  chat: 'chat.send',
  map: 'map.manage',
  console: 'console.run',
  runtime: 'server.runtime',
  update: 'server.update',
  settings: 'server.settings',
  bansView: 'bans.view',
  bansLift: 'bans.lift',
  audit: 'audit.view',
  usersManage: 'users.manage',
  rbacManage: 'rbac.manage',
  authManage: 'auth.manage',
  create: 'servers.create',
  delete: 'servers.delete',
  connection: 'servers.connection',
  updateCommand: 'servers.update_command',
  tags: 'servers.tags',
} as const

export const useAuth = defineStore('auth', () => {
  const me = ref<AuthMe | null>(null)
  const checked = ref(false)
  /** the first answer is still missing because the panel could not be reached or failed (not a 401): the page shows a retry instead of guessing */
  const loadFailed = ref(false)
  const loadError = ref<unknown>(null)

  /** Asks who is signed in. `checked` becomes true only with an answer: a session or a 401. Anything else throws and, while there is no answer yet, sets `loadFailed`. */
  async function load() {
    try {
      me.value = await api.me()
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 401) {
        if (!checked.value) {
          loadFailed.value = true
          loadError.value = e
        }
        throw e
      }
      me.value = null
    }
    checked.value = true
    loadFailed.value = false
    loadError.value = null
  }
  // servers whose rights were asked for once: one that stays unknown is not asked for again and again
  const asked = new Set<string>()
  /**
   * The rights per server come with the account (`me.servers`) when the page loads. A server that was added since is not
   * in it, and its tabs would stay hidden until the page is loaded again: ask once more when one turns up.
   */
  async function ensureServers(ids: Iterable<string>) {
    if (!me.value) return
    const fresh = [...ids].filter((id) => !me.value!.servers[id] && !asked.has(id))
    if (!fresh.length) return
    fresh.forEach((id) => asked.add(id))
    try {
      await load()
    } catch {
      fresh.forEach((id) => asked.delete(id)) /* the next event asks again */
    }
  }
  /** Returns the outcome: a second step is needed (no session yet) or the session is open. */
  async function login(username: string, password: string): Promise<LoginOutcome> {
    const out = await api.login(username, password)
    if (out?.twoFactor) return out
    await load()
    return {}
  }
  /** The second step: a code of the app, a recovery code or a passkey. Returns the recovery codes left, when one was used. */
  async function secondStep(method: 'totp' | 'recovery' | 'passkey', code = ''): Promise<number | undefined> {
    let left: number | undefined
    if (method === 'passkey') {
      const { getPasskey } = await import('../lib/webauthn')
      const opts = await api.secondStepPasskeyBegin()
      await api.secondStepPasskeyFinish(await getPasskey(opts))
    } else left = (await api.secondStep(method, code))?.recoveryLeft
    await load()
    return left
  }
  async function passkeyLogin() {
    const { getPasskey } = await import('../lib/webauthn')
    const opts = await api.passkeyLoginBegin()
    await api.passkeyLoginFinish(await getPasskey(opts))
    await load()
  }
  /**
   * Only an answer of the panel ends the session here: 204 (done) or 401 (it was over already). A network error or a 5xx
   * leaves the session open on the server, so the page stays and says so. Returns whether the person is signed out.
   */
  async function logout(): Promise<boolean> {
    try {
      await api.logout()
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 401) {
        useToasts().error(i18n.global.t('menu.logoutFailed'))
        return false
      }
    }
    expire()
    return true
  }
  function expire() {
    me.value = null
    asked.clear()
    clearSessionData()
  }
  onUnauthorized(expire)

  /** Does the user hold a scopable permission on this server? */
  const can = (perm: string, serverId: string) => !!me.value?.servers[serverId]?.includes(perm)
  /** ... on at least one server? */
  const canAny = (perm: string) => Object.values(me.value?.servers ?? {}).some((p) => p.includes(perm))
  /** ... on every server (a scope-all binding)? Creating a server needs it for what it sets. */
  const canEverywhere = (perm: string) => !!me.value?.allPermissions.includes(perm)
  /** Does the user hold a global-only permission? */
  const canGlobal = (perm: string) => !!me.value?.globalPermissions.includes(perm)
  const username = computed(() => me.value?.user ?? '')
  return {
    me,
    checked,
    loadFailed,
    loadError,
    load,
    ensureServers,
    login,
    secondStep,
    passkeyLogin,
    logout,
    expire,
    can,
    canAny,
    canEverywhere,
    canGlobal,
    username,
  }
})
