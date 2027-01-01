<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The head of a page. Desktop: heading, intro and the main action as a button with text; `dense` is one line of 40 px above
// a table (docs/design.md "Desktop"), with the intro behind a button. Phone: the heading stands in the
// top bar (AppShell), the main action is an icon there, the intro is two lines that open on a tap.
import { bidiSafe } from '../i18n/bidi'
import { nextTick, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { Info } from 'lucide-vue-next'
import Popover from './Popover.vue'
import { useWide } from '../lib/useMedia'

const props = defineProps<{
  title: string
  intro?: string
  /** no margin below: the page spaces its parts itself */ flush?: boolean
  dense?: boolean
  action?: string
  icon?: Component
  busy?: boolean
  testid?: string
}>()
const emit = defineEmits<{ action: [] }>()
const wide = useWide()
const open = ref(false)
const { t, locale } = useI18n()
// the two-line clamp hides text only when the intro is longer: then a visible "Show more" says that it opens
const text = ref<HTMLElement>()
const cut = ref(false)
async function measure() {
  await nextTick()
  const e = text.value
  cut.value = !!e && !open.value && e.scrollHeight > e.clientHeight + 1
}
onMounted(measure)
watch(() => [props.intro, locale.value, wide.value], measure)
</script>

<template>
  <header v-if="wide && dense" class="flex h-[40px] flex-none items-center gap-[12px] px-4 text-[14px]">
    <h1 class="flex-none text-[18px] font-bold">{{ bidiSafe(title) }}</h1>
    <Popover v-if="intro" :label="t('common.showMore')" class="ctl ctl-icon ctl-ghost -ms-[8px]"
      ><template #button><Info :size="18" aria-hidden="true" /></template>
      <p class="m-0 max-w-[420px]">{{ intro }}</p></Popover
    >
    <slot />
    <button
      v-if="action"
      type="button"
      class="ctl ctl-primary ms-auto"
      :disabled="busy"
      :data-testid="testid"
      @click="emit('action')"
    >
      <component :is="icon" v-if="icon" :size="16" aria-hidden="true" />{{ action }}
    </button>
  </header>
  <header v-else-if="wide" :class="flush ? '' : 'mb-4'">
    <div class="flex items-center gap-3">
      <h1 class="flex-1 text-2xl font-extrabold">{{ bidiSafe(title) }}</h1>
      <button
        v-if="action"
        type="button"
        class="btn btn-primary"
        :disabled="busy"
        :data-testid="testid"
        @click="emit('action')"
      >
        <component :is="icon" v-if="icon" :size="18" :class="busy ? 'animate-spin' : ''" aria-hidden="true" />{{
          action
        }}
      </button>
      <slot name="actions" />
    </div>
    <p v-if="intro" class="m-0 mt-1 max-w-prose text-muted">{{ intro }}</p>
  </header>
  <template v-else>
    <h1 class="sr-only">{{ bidiSafe(title) }}</h1>
    <Teleport defer to="#page-actions">
      <button
        v-if="action"
        type="button"
        class="btn btn-ghost btn-icon text-accent-text"
        :disabled="busy"
        :aria-label="action"
        :title="action"
        :data-testid="testid"
        @click="emit('action')"
      >
        <component :is="icon" v-if="icon" :size="22" :class="busy ? 'animate-spin' : ''" aria-hidden="true" />
      </button>
      <slot name="actions" />
    </Teleport>
    <button
      v-if="intro"
      type="button"
      class="row-sub block w-full bg-transparent p-0 text-start"
      :class="flush ? '' : 'mb-3'"
      :aria-expanded="open"
      @click="
        () => {
          open = !open
          if (!open) void measure()
        }
      "
    >
      <span ref="text" :class="open ? 'block' : 'line-clamp-2'">{{ intro }}</span><span
        v-if="cut || open"
        class="mt-0.5 block font-semibold text-accent-text"
        data-testid="intro-toggle"
        >{{ open ? t('common.showLess') : t('common.showMore') }}</span
      >
    </button>
  </template>
</template>
