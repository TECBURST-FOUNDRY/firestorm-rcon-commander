<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// "Tell all players" under a ban, kick or mute, with the line as they will read it.
import { bidiSafe } from '../i18n/bidi'
import { computed, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { announceLine, gameReason, type AnnounceKind } from '../lib/announce'

const props = defineProps<{ kind: AnnounceKind; name: string; reason: string; minutes?: number }>()
const on = defineModel<boolean>({ required: true })
const { t } = useI18n()
const id = useId()
// no reason yet: a tap on a suggestion or the field above fills the gap
const line = computed(() =>
  announceLine(props.kind, props.name, gameReason(props.reason, t) || '[reason]', props.minutes),
)
</script>

<template>
  <div class="flex flex-col gap-1" data-testid="announce">
    <label class="check"
      ><input v-model="on" type="checkbox" :aria-describedby="on ? id : undefined" />{{ t('announce.tell') }}</label
    >
    <p v-if="on" :id="id" class="hint m-0">
      <template v-if="line"
        >{{ t('announce.reads') }}
        <span
          lang="en"
          dir="ltr"
          class="font-semibold text-text [overflow-wrap:anywhere]"
          data-testid="announce-line"
          >{{ bidiSafe(line) }}</span
        ></template
      ><template v-else>{{ t('announce.noName') }}</template>
    </p>
  </div>
</template>
