<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The identifiers of a player or session, with copy buttons. `o.keys` stands in for values the viewer may not see.
import Sensitive from './Sensitive.vue'
import { keyed } from '../lib/keys'
import type { IdKeys } from '../api'

defineProps<{ o: { ip?: string; hwid?: string; uuid?: string; steamId?: string; keys?: IdKeys } }>()
</script>

<template>
  <dl class="card m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 px-3.5 py-2">
    <dt class="text-muted">IP</dt>
    <dd class="m-0"><Sensitive :value="o.ip ?? ''" kind="ip" :keyed="keyed(o, 'ip')" copy /></dd>
    <dt class="text-muted">HWID</dt>
    <dd class="m-0"><Sensitive :value="o.hwid ?? ''" kind="hwid" :keyed="keyed(o, 'hwid')" copy /></dd>
    <dt class="text-muted">UUID</dt>
    <dd class="m-0"><Sensitive :value="o.uuid ?? ''" kind="uuid" :keyed="keyed(o, 'uuid')" copy /></dd>
    <dt class="text-muted">Steam</dt>
    <dd class="m-0"><Sensitive :value="o.steamId ?? ''" kind="steam" :keyed="keyed(o, 'steamId')" copy /></dd>
    <slot />
  </dl>
</template>
