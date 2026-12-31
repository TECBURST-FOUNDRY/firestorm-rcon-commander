<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Free text from the game (log lines, chat, console output): masked in privacy mode, and kept apart from the text around it in both writing directions (dir="ltr" for what is a line of code).
// `plain`: without an element of its own, in a line that is cut off: there the line itself has dir="auto", which does not
// look into a <bdi>, and a name is cut at its end and not at its start.
import { computed } from 'vue'
import { usePrefs } from '../stores/prefs'
import { bidiSafe } from '../i18n/bidi'
import { maskText } from '../lib/masker'

const props = defineProps<{ text: string; plain?: boolean }>()
const prefs = usePrefs()
const shown = computed(() => { const text = bidiSafe(props.text); return prefs.privacy ? maskText(text) : text })
</script>

<template><template v-if="plain">{{ shown }}</template><bdi v-else>{{ shown }}</bdi></template>
