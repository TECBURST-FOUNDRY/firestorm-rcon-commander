<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// A button with a panel beside it (settings, details). Not modal: a click elsewhere or Escape closes it, and Escape puts
// the focus back on the button. The panel lies in the top layer, so no scrolling box cuts it off.
import { nextTick, ref, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import { placeAt, type Side } from '../lib/place'
import { vTip } from '../lib/tip'

defineOptions({ inheritAttrs: false })
const props = withDefaults(
  defineProps<{ label: string; side?: Side; /** the button shows the label itself */ plain?: boolean }>(),
  { side: 'below' },
)
const id = useId()
const open = ref(false)
const button = ref<HTMLButtonElement>()
const panel = ref<HTMLElement>()
let wasOpen = false
/** The press that closes the panel must not open it again with its click. */
const down = () => {
  wasOpen = open.value
}
async function toggle(e: MouseEvent) {
  const el = panel.value!
  if (e.detail && wasOpen) {
    wasOpen = false
    el.hidePopover()
    return
  }
  if (el.matches(':popover-open')) return el.hidePopover()
  open.value = true
  await nextTick()
  el.showPopover()
  placeAt(el, button.value!.getBoundingClientRect(), props.side)
}
const hide = () => {
  if (panel.value?.matches(':popover-open')) panel.value.hidePopover()
}
const route = useRoute()
watch(() => route.path, hide)
defineExpose({ hide })
</script>

<template>
  <button
    v-bind="$attrs"
    ref="button"
    v-tip="plain ? undefined : label"
    type="button"
    :aria-label="label"
    :aria-expanded="open"
    :aria-controls="id"
    @pointerdown="down"
    @click="toggle"
  >
    <slot name="button" :open="open" />
  </button>
  <div
    :id="id"
    ref="panel"
    popover="auto"
    class="pop"
    role="group"
    :aria-label="label"
    @toggle="open = ($event as ToggleEvent).newState === 'open'"
  >
    <slot v-if="open" />
  </div>
</template>
