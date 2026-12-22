<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Free text from the game (log lines, chat, console output): masked in privacy mode.
import { computed } from 'vue'
import { usePrefs } from '../stores/prefs'
import { maskText } from '../lib/masker'

const props = defineProps<{ text: string }>()
const prefs = usePrefs()
const shown = computed(() => (prefs.privacy ? maskText(props.text) : props.text))
</script>

<template>{{ shown }}</template>
