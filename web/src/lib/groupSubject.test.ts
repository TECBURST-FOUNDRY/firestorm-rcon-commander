// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { BindingProvider } from '../api/types'
import { composeSubject, describeSubject, discordSubject, oidcSubject } from './groupSubject'

const GUILD = '700000000000001'
const discord: BindingProvider = { id: 'discord', kind: 'discord', name: 'Our Discord', guildId: GUILD }
const keycloak: BindingProvider = { id: 'keycloak', kind: 'oidc', name: 'Keycloak' }

describe('discordSubject', () => {
  it('takes a role id', () => {
    expect(discordSubject(GUILD, '900000000000001', false)).toEqual({
      ok: true,
      subject: `discord:${GUILD}:900000000000001`,
    })
    expect(discordSubject(GUILD, ' 12345 ', false)).toEqual({ ok: true, subject: `discord:${GUILD}:12345` })
  })
  it('refuses a role name, however it looks', () => {
    for (const n of ['Moderators', 'mods 2', '@Admin', '123abc', '12 345', 'discord:1:2']) {
      expect(discordSubject(GUILD, n, false), n).toEqual({ ok: false, problem: 'role_name' })
    }
  })
  it('wants 5 to 25 digits', () => {
    expect(discordSubject(GUILD, '1234', false)).toEqual({ ok: false, problem: 'role_length' })
    expect(discordSubject(GUILD, '1'.repeat(26), false)).toEqual({ ok: false, problem: 'role_length' })
    expect(discordSubject(GUILD, '1'.repeat(25), false).ok).toBe(true)
  })
  it('asks for nothing yet while empty', () => {
    expect(discordSubject(GUILD, '  ', false)).toEqual({ ok: false, problem: 'empty' })
  })
  it('every member is the server id twice and ignores the field', () => {
    expect(discordSubject(GUILD, 'garbage', true)).toEqual({ ok: true, subject: `discord:${GUILD}:${GUILD}` })
  })
  it('needs a server id from the provider', () => {
    expect(discordSubject('', '12345', false)).toEqual({ ok: false, problem: 'no_guild' })
    expect(discordSubject('abc', '12345', true)).toEqual({ ok: false, problem: 'no_guild' })
  })
})

describe('oidcSubject', () => {
  it('keeps the name exactly, colons and spaces inside included', () => {
    expect(oidcSubject('keycloak', 'moderators')).toEqual({ ok: true, subject: 'group:keycloak:moderators' })
    expect(oidcSubject('keycloak', '/team/Mods A:b')).toEqual({ ok: true, subject: 'group:keycloak:/team/Mods A:b' })
  })
  it('refuses empty, padded and too long names', () => {
    expect(oidcSubject('keycloak', '')).toEqual({ ok: false, problem: 'empty' })
    expect(oidcSubject('keycloak', ' mods')).toEqual({ ok: false, problem: 'group_padded' })
    expect(oidcSubject('keycloak', 'x'.repeat(129))).toEqual({ ok: false, problem: 'group_long' })
    expect(oidcSubject('keycloak', 'x'.repeat(128)).ok).toBe(true)
  })
})

describe('composeSubject', () => {
  const f = { role: '', everyone: false, group: '' }
  it('follows the kind of the provider', () => {
    expect(composeSubject(discord, { ...f, role: '900000000000001' })).toEqual({
      ok: true,
      subject: `discord:${GUILD}:900000000000001`,
    })
    expect(composeSubject(keycloak, { ...f, group: 'mods' })).toEqual({ ok: true, subject: 'group:keycloak:mods' })
    expect(composeSubject(undefined, f).ok).toBe(false)
  })
})

describe('describeSubject', () => {
  const ps = [discord, keycloak]
  it('names the provider and the group or role id', () => {
    expect(describeSubject('group:keycloak:mods', ps)).toEqual({
      providerName: 'Keycloak',
      label: 'mods',
      kind: 'group',
    })
    expect(describeSubject(`discord:${GUILD}:900000000000001`, ps)).toEqual({
      providerName: 'Our Discord',
      label: '900000000000001',
      kind: 'discord-role',
    })
    expect(describeSubject(`discord:${GUILD}:${GUILD}`, ps)).toEqual({
      providerName: 'Our Discord',
      label: '',
      kind: 'discord-all',
    })
  })
  it('survives a provider that is gone', () => {
    expect(describeSubject('group:old:mods', ps).providerName).toBe('old')
    expect(describeSubject('discord:555555:666666', ps).providerName).toBe('Discord')
  })
})
