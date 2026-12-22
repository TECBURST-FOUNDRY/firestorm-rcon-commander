<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
const props = defineProps<{ team: string }>()
const { t } = useI18n()
const cls = computed(() => (props.team === 'GDI' ? 'text-gdi' : props.team === 'Nod' ? 'text-nod' : 'text-muted'))
const label = computed(() => (props.team === 'Spectator' ? t('team.spectator') : props.team))
</script>

<template>
  <span class="inline-flex items-center gap-1.5 font-bold" :class="cls">
    <span class="inline-block h-2.5 w-2.5 rounded-sm bg-current" aria-hidden="true" />{{ label }}
  </span>
</template>
