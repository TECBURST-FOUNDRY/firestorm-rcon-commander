<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// A "?" button that opens a short text on tap (never only on hover); a second tap or Escape closes it. It renders two
// siblings: the button and the text, which takes the full line: put it in a flex-wrap row (a legend or label row).
import { ref } from 'vue'
import { CircleQuestionMark } from 'lucide-vue-next'

defineProps<{ label: string; /** the text; or use the default slot */ text?: string }>()
const open = ref(false)
const id = `help-${Math.random().toString(36).slice(2, 8)}`
</script>

<template>
  <button
    type="button"
    class="btn btn-ghost btn-icon text-muted"
    :aria-label="label"
    :aria-expanded="open"
    :aria-controls="id"
    data-testid="help-tip"
    @click="open = !open"
    @keydown.esc="open = false"
  >
    <CircleQuestionMark :size="20" aria-hidden="true" />
  </button>
  <p
    v-if="open"
    :id="id"
    class="hint m-0 basis-full"
    role="note"
    data-testid="help-tip-text"
    @keydown.esc="open = false"
  >
    <slot>{{ text }}</slot>
  </p>
</template>
