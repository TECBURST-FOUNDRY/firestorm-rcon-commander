<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { searchText } from '../../i18n/bidi'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { usePageFill } from '../../lib/page'
import { ArrowDown, Maximize2, Minimize2, Pause, Play } from 'lucide-vue-next'
import { useServer } from '../../lib/serverContext'
import { LOG_KINDS, viewKind } from '../../lib/logparse'
import { maskShown } from '../../lib/masker'
import { fmtTime, zoneHint } from '../../lib/format'
import { useStickyScroll } from '../../lib/useStickyScroll'
import { usePrefs } from '../../stores/prefs'
import type { LogLine } from '../../api'
import MaskedText from '../../components/MaskedText.vue'
import FilterSheet from '../../components/FilterSheet.vue'
import SearchField from '../../components/SearchField.vue'
import { useWide } from '../../lib/useMedia'

const { t } = useI18n()
const fill = usePageFill()
const ctx = useServer()
const prefs = usePrefs()
const box = ref<HTMLElement>()
const q = ref('')
const kinds = ref(new Set<string>())
const paused = ref(false)
const full = ref(false)
const frozen = ref<LogLine[]>([])
const wide = useWide()
const RENDER_MAX = 1000

const source = computed(() => (paused.value ? frozen.value : ctx.lines.value))
const lines = computed(() => {
  const needle = searchText(q.value.trim())
  const out: LogLine[] = []
  const src = source.value
  for (let i = src.length - 1; i >= 0 && out.length < RENDER_MAX; i--) {
    const l = src[i]!
    if (kinds.value.size && !kinds.value.has(viewKind(l))) continue
    // match against what is displayed, so privacy mode cannot be probed by searching
    if (needle && !searchText(prefs.privacy ? maskShown(l.text) : l.text).includes(needle)) continue
    out.push(l)
  }
  return out.reverse()
})
const newCount = computed(() => (paused.value ? Math.max(0, ctx.lines.value.length - frozen.value.length) : 0))
const { atBottom, onScroll, toBottom } = useStickyScroll(box, () => lines.value.length, paused)

function togglePause() {
  paused.value = !paused.value
  if (paused.value) frozen.value = ctx.lines.value
  else void toBottomSoon()
}
async function toBottomSoon() {
  await Promise.resolve()
  setTimeout(toBottom, 0)
}
function toggleKind(k: string) {
  const s = new Set(kinds.value)
  s.has(k) ? s.delete(k) : s.add(k)
  kinds.value = s
}
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape' && full.value) full.value = false
}
onMounted(() => {
  window.addEventListener('keydown', onKey)
  void toBottomSoon()
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  document.body.style.overflow = ''
})
watch(full, (v) => {
  document.body.style.overflow = v ? 'hidden' : ''
  void toBottomSoon()
})
</script>

<template>
  <div
    :class="
      full
        ? 'fixed inset-0 z-50 flex flex-col bg-bg p-3 pt-[calc(.75rem+env(safe-area-inset-top))]'
        : fill
          ? 'flex min-h-0 flex-auto flex-col'
          : ''
    "
    :role="full ? 'dialog' : undefined"
    :aria-label="full ? t('tabs.log') : undefined"
  >
    <p v-if="!full" class="hint !mt-0 mb-2">{{ t('log.intro') }}</p>
    <i v-if="paused" hidden data-keep />
    <div class="mb-2 flex items-center gap-2">
      <SearchField id="log-q" v-model="q" :label="t('log.filter')" />
      <FilterSheet v-if="!wide" :count="kinds.size" @clear="kinds = new Set()">
        <div class="list" role="group" :aria-label="t('log.types')">
          <label v-for="k in LOG_KINDS" :key="k" class="row"
            ><input
              type="checkbox"
              class="h-5 w-5 flex-none accent-[var(--accent)]"
              :checked="kinds.has(k)"
              @change="toggleKind(k)"
            /><span class="row-title">{{ t(`kind.${k}`) }}</span></label
          >
        </div>
      </FilterSheet>
      <button
        type="button"
        class="btn max-lg:!px-0"
        :aria-pressed="paused"
        :class="paused ? 'btn-primary' : ''"
        :aria-label="paused ? t('log.resume') : t('log.pause')"
        @click="togglePause"
      >
        <Play v-if="paused" :size="18" aria-hidden="true" /><Pause v-else :size="18" aria-hidden="true" /><span
          class="max-lg:hidden"
          >{{ paused ? t('log.resume') : t('log.pause') }}</span
        >
        <span v-if="newCount" class="badge num max-lg:me-1"
          ><bdi dir="ltr">+{{ newCount }}</bdi></span
        >
      </button>
      <button
        type="button"
        class="btn btn-icon"
        :aria-label="full ? t('log.exitFullscreen') : t('log.fullscreen')"
        :aria-pressed="full"
        @click="full = !full"
      >
        <Minimize2 v-if="full" :size="18" aria-hidden="true" /><Maximize2 v-else :size="18" aria-hidden="true" />
      </button>
    </div>
    <div v-if="wide" class="mb-2 flex items-center gap-2">
      <div class="scroll-x flex min-w-0 flex-1 gap-2" role="group" :aria-label="t('log.types')">
        <button
          v-for="k in LOG_KINDS"
          :key="k"
          type="button"
          class="chip"
          :aria-pressed="kinds.has(k)"
          @click="toggleKind(k)"
        >
          {{ t(`kind.${k}`) }}
        </button>
      </div>
      <span
        v-if="zoneHint()"
        class="badge flex-none"
        :title="t('menu.zoneShown', { zone: zoneHint() })"
        data-testid="zone-hint"
        >{{ zoneHint() }}</span
      >
    </div>
    <div class="relative" :class="full || fill ? 'flex min-h-0 flex-auto flex-col' : ''">
      <div
        ref="box"
        class="logbox card overflow-y-auto overscroll-contain py-1.5"
        :class="full || fill ? 'min-h-0 flex-auto' : 'h-[58dvh] min-h-56 lg:h-[66dvh]'"
        role="log"
        :aria-label="t('tabs.log')"
        tabindex="0"
        @scroll.passive="onScroll"
      >
        <p v-if="!lines.length" class="m-0 p-6 text-center font-sans text-muted" dir="auto">
          {{ ctx.lines.value.length ? t('log.noMatch') : t('log.waiting') }}
        </p>
        <div v-for="l in lines" :key="l.seq" class="logline">
          <time class="t num" :datetime="l.ts">{{ fmtTime(l.ts) }}</time>
          <span class="min-w-0 break-words" :class="`k-${viewKind(l)}`"><MaskedText dir="ltr" :text="l.text" /></span>
        </div>
      </div>
      <button
        v-if="!atBottom && !paused"
        type="button"
        class="btn btn-primary absolute bottom-3 end-3 shadow-[var(--shadow)]"
        @click="toBottom"
      >
        <ArrowDown :size="18" aria-hidden="true" />{{ t('log.jump') }}
      </button>
    </div>
    <p class="row-sub m-0 mt-1.5 flex items-center gap-2">
      <span class="dot" :class="ctx.logStatus.value === 'open' ? 'dot-online' : 'dot-connecting'" aria-hidden="true" />
      {{ ctx.logStatus.value === 'open' ? t('live.on') : t('live.reconnecting') }} ·
      {{ t('log.count', { n: lines.length }) }}<span v-if="!wide && zoneHint()"> · {{ zoneHint() }}</span>
    </p>
  </div>
</template>
