<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertTriangle, CheckCircle2, Info, X } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useToasts } from '../stores/toast'
import MaskedText from './MaskedText.vue'
import { onDialogsChange, topDialog } from '../lib/openDialogs'
const toasts = useToasts()
const { t } = useI18n()

// An open modal dialog sits above everything else and makes the page behind it inert: a message below it would be neither
// seen nor announced. While one is open, the messages live inside it (at the top, clear of its buttons); when the last is gone they return.
const root = ref<HTMLElement>()
const inDialog = ref(false)
let home: { parent: Node; next: Node | null } | null = null
function place() {
  const el = root.value
  if (!el) return
  home ??= el.parentNode ? { parent: el.parentNode, next: el.nextSibling } : null
  const dlg = topDialog()
  if (dlg) {
    if (el.parentNode !== dlg) dlg.appendChild(el)
  } else if (home && el.parentNode !== home.parent)
    home.parent.insertBefore(el, home.next && home.next.parentNode === home.parent ? home.next : null)
  inDialog.value = !!dlg
}
let stop = () => {}
onMounted(() => {
  place()
  stop = onDialogsChange(place)
})
onBeforeUnmount(() => stop())
// before a message is drawn, so that it appears in the place where it will be heard
watch(() => toasts.items.length, place, { flush: 'pre' })
</script>

<template>
  <div
    ref="root"
    class="pointer-events-none fixed inset-x-0 z-[60] flex flex-col items-center gap-2 px-3"
    :class="
      inDialog
        ? 'top-[max(0.75rem,env(safe-area-inset-top))]'
        : 'bottom-[calc(5.5rem+env(safe-area-inset-bottom))] lg:bottom-6'
    "
    aria-live="polite"
    data-testid="toasts"
  >
    <div
      v-for="x in toasts.items"
      :key="x.id"
      class="card pointer-events-auto flex w-full max-w-md items-start gap-3 p-3 shadow-[var(--shadow)]"
      :class="x.kind === 'error' ? 'border-danger-text' : ''"
      :role="x.kind === 'error' ? 'alert' : 'status'"
    >
      <AlertTriangle
        v-if="x.kind === 'error'"
        :size="20"
        class="mt-0.5 flex-none text-danger-text"
        aria-hidden="true"
      />
      <CheckCircle2 v-else-if="x.kind === 'ok'" :size="20" class="mt-0.5 flex-none text-ok" aria-hidden="true" />
      <Info v-else :size="20" class="mt-0.5 flex-none text-info" aria-hidden="true" />
      <div class="min-w-0 flex-1">
        <div class="font-semibold"><MaskedText :text="x.text" /></div>
        <div v-if="x.detail" class="break-words text-muted"><MaskedText :text="x.detail" /></div>
      </div>
      <button
        type="button"
        class="btn btn-ghost btn-icon -my-1 -me-1"
        :aria-label="t('common.close')"
        @click="toasts.dismiss(x.id)"
      >
        <X :size="18" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>
