<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { dialogOpened } from '../lib/openDialogs'
import { backdropGesture } from '../lib/backdrop'

const props = defineProps<{ modelValue: boolean; title: string; wide?: boolean; ban?: boolean; description?: string }>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; closed: [] }>()
const { t } = useI18n()
const el = ref<HTMLDialogElement>()
let gone = () => {}
const uid = `dlg-${Math.random().toString(36).slice(2, 8)}`

const ask = () => emit('update:modelValue', false)
function present(d: HTMLDialogElement) {
  d.showModal()
  gone = dialogOpened(ask, d)
}
watch(
  () => props.modelValue,
  async (open) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (open && !d.open) {
      present(d)
      // phone: don't pop the keyboard unasked; focus the first field only on pointer devices
      if (matchMedia('(pointer: fine)').matches)
        d.querySelector<HTMLElement>('[data-autofocus], input:not([type=checkbox]), textarea')?.focus()
    } else if (!open && d.open) {
      gone()
      d.close()
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => gone())

/** Escape only asks, like the button and the backdrop: whether it closes is up to the page (a running action stops first). */
function onCancel(e: Event) {
  if (e.target !== el.value) return // a file field inside has a cancel event of its own
  e.preventDefault()
  ask()
}
/** Closed by the page, or by the browser without asking (it does so on a second Escape in a row): then the page still has its say. */
async function onClose() {
  gone()
  if (props.modelValue) {
    ask()
    await nextTick()
    const d = el.value
    if (props.modelValue && d?.isConnected && !d.open) return present(d)
  }
  emit('closed')
}
// closes only when the press began and ended on the backdrop (a text selection that ends there must not)
const gesture = backdropGesture()
// nor the second click of the double click that opened it: the backdrop may lie where the button was
const onBackdrop = (e: MouseEvent) => {
  if (gesture.click(e.target === el.value) && e.detail < 2) emit('update:modelValue', false)
}
</script>

<template>
  <dialog
    ref="el"
    class="dlg"
    :class="{ 'dlg-wide': wide, 'dlg-ban': ban }"
    :aria-labelledby="uid"
    @cancel="onCancel"
    @close="onClose"
    @pointerdown="gesture.down($event.target === el)"
    @pointerup="gesture.up($event.target === el)"
    @click="onBackdrop"
  >
    <template v-if="modelValue">
      <header
        class="flex gap-3 border-b border-border px-4 py-2 sm:px-5 sm:py-3"
        :class="description ? 'items-start' : 'items-center'"
      >
        <div class="min-w-0 flex-1">
          <h2 :id="uid" class="m-0 text-lg font-bold leading-snug">{{ bidiSafe(title) }}</h2>
          <p v-if="description" class="m-0 mt-0.5 text-muted max-sm:text-[13px] max-sm:leading-snug">
            {{ bidiSafe(description) }}
          </p>
        </div>
        <button
          type="button"
          class="btn btn-ghost btn-icon -me-2"
          :aria-label="t('common.close')"
          @click="emit('update:modelValue', false)"
        >
          <X :size="20" aria-hidden="true" />
        </button>
      </header>
      <div class="min-h-0 flex-auto overflow-y-auto px-4 py-3 sm:px-5 sm:py-4"><slot /></div>
      <footer
        v-if="$slots.footer"
        class="flex flex-wrap justify-end gap-2 border-t border-border bg-surface px-4 py-2.5 sm:px-5 sm:py-3"
      >
        <slot name="footer" />
      </footer>
    </template>
  </dialog>
</template>
