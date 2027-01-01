<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Everything a ban says: in the card on a desktop, in the sheet of a row on a phone.
import { bidiSafe } from '../i18n/bidi'
import { useI18n } from 'vue-i18n'
import type { Ban } from '../api'
import { fmtDateTime, fmtRelative, zoneHint } from '../lib/format'
import { knownOf } from '../lib/keys'
import Sensitive from './Sensitive.vue'

defineProps<{ b: Ban; scope: string }>()
const { t } = useI18n()
/** The identifiers a ban blocks on: HWID, SteamID and UUID when set; the IP only with matchIp. */
const matchesOn = (b: Ban) =>
  [
    (b.hwid || b.known?.hwid) && 'HWID',
    (b.steamId || b.known?.steamId) && 'SteamID',
    (b.uuid || b.known?.uuid) && 'UUID',
    b.matchIp && (b.ip || b.known?.ip) && 'IP',
  ].filter(Boolean) as string[]
</script>

<template>
  <dl class="m-0 grid grid-cols-[5.2rem_1fr] gap-x-2 gap-y-0.5">
    <dt class="text-muted">{{ t('bans.scope') }}</dt>
    <dd class="m-0">
      <span class="badge" :class="b.reach === 'all' ? 'badge-accent' : ''" data-testid="ban-reach" dir="auto">{{
        bidiSafe(scope)
      }}</span>
    </dd>
    <template v-if="b.createdBy"
      ><dt class="text-muted">{{ t('bans.by') }}</dt>
      <dd class="m-0 break-words">
        <bdi>{{ bidiSafe(b.createdBy) }}</bdi><span v-if="b.liftedBy" class="text-muted">
          · {{ t('bans.liftedBy', { name: b.liftedBy }) }}</span
        >
      </dd></template
    >
    <dt class="text-muted">{{ t('bans.created') }}</dt>
    <dd class="m-0">
      {{ fmtDateTime(b.createdAt) }}<span v-if="zoneHint()" class="text-muted"> {{ zoneHint() }}</span>
    </dd>
    <dt class="text-muted">{{ t('bans.until') }}</dt>
    <dd class="m-0">{{ b.expiresAt ? fmtDateTime(b.expiresAt) : t('duration.perm') }}</dd>
    <dt class="text-muted">{{ t('bans.hits') }}</dt>
    <dd class="m-0 num">
      {{ b.hits }}<span v-if="b.lastHitAt" class="text-muted"> · {{ fmtRelative(b.lastHitAt) }}</span>
    </dd>
    <dt class="text-muted">{{ t('bans.matchesOn') }}</dt>
    <dd class="m-0 flex flex-wrap gap-1.5">
      <span v-for="m in matchesOn(b)" :key="m" class="badge badge-accent" data-testid="ban-match">{{
        bidiSafe(m)
      }}</span><span v-if="!matchesOn(b).length" class="text-muted">–</span>
    </dd>
    <template v-if="b.ip || b.known?.ip"
      ><dt class="text-muted">IP</dt>
      <dd class="m-0">
        <Sensitive :value="b.ip" kind="ip" :keyed="knownOf(b, 'ip')" copy />{{ ' '
        }}<span v-if="!b.matchIp" class="text-muted">{{ t('bans.ipNotMatched') }}</span>
      </dd></template
    >
    <template v-if="b.hwid || b.known?.hwid"
      ><dt class="text-muted">HWID</dt>
      <dd class="m-0"><Sensitive :value="b.hwid" kind="hwid" :keyed="knownOf(b, 'hwid')" copy /></dd
    ></template>
    <template v-if="b.uuid || b.known?.uuid"
      ><dt class="text-muted">UUID</dt>
      <dd class="m-0"><Sensitive :value="b.uuid" kind="uuid" :keyed="knownOf(b, 'uuid')" copy /></dd
    ></template>
    <template v-if="b.steamId || b.known?.steamId"
      ><dt class="text-muted">Steam</dt>
      <dd class="m-0"><Sensitive :value="b.steamId" kind="steam" :keyed="knownOf(b, 'steamId')" copy /></dd
    ></template>
  </dl>
</template>
