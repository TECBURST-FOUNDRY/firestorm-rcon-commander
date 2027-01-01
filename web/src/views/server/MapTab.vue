<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeftRight, Flag, Megaphone, Map as MapIcon } from 'lucide-vue-next'
import { useWide } from '../../lib/useMedia'
import { api, type ServerAction } from '../../api'
import { errorMessage } from '../../i18n'
import { playersOn } from '../../lib/serverActions'
import { useServer } from '../../lib/serverContext'
import { useToasts } from '../../stores/toast'
import { confirm } from '../../components/confirm'

const { t } = useI18n()
const wide = useWide()
const ctx = useServer()
const toasts = useToasts()
const busy = ref(false)
const rotation = computed(() => ctx.detail.value?.rotation ?? [])
const current = computed(() => ctx.summary.value?.map ?? '')
const online = computed(() => ctx.summary.value?.state === 'online')

async function run(action: ServerAction, text: string | undefined, okKey: string) {
  busy.value = true
  try {
    await api.action(ctx.id.value, { action, text })
    toasts.ok(t(okKey, { map: text }))
    await ctx.reload()
  } catch (e) {
    toasts.error(errorMessage(e))
  } finally {
    busy.value = false
  }
}
const here = () => (ctx.summary.value ? playersOn(ctx.summary.value) : null)
async function changeMap(m: string) {
  if (
    await confirm({
      title: t('map.changeTitle', { map: m }),
      body: t('map.changeBody', { n: here() ?? '–' }),
      confirmLabel: t('map.change'),
    })
  )
    await run('changemap', m, 'map.changed')
}
async function endRound() {
  if (await confirm({ title: t('map.endTitle'), body: t('map.endBody'), confirmLabel: t('map.end'), danger: true }))
    await run('endmap', undefined, 'map.ended')
}
async function swap() {
  if (await confirm({ title: t('map.swapTitle'), body: t('map.swapBody'), confirmLabel: t('map.swap') }))
    await run('swapteams', undefined, 'map.swapped')
}
</script>

<template>
  <div v-if="!wide" class="grid gap-4">
    <section>
      <h2 class="list-head">{{ t('map.rotation') }}</h2>
      <p v-if="online && rotation.length" class="row-sub mx-3.5 mb-1.5 mt-0">{{ t('map.rotationHint') }}</p>
      <p v-if="!online || !rotation.length" class="card m-0 px-3.5 py-3 text-muted">
        {{ online ? t('map.noRotation') : t('map.offline') }}
      </p>
      <ul v-else class="list">
        <li v-for="m in rotation" :key="m">
          <button
            type="button"
            class="row"
            :class="m === current ? 'row-on !opacity-100' : ''"
            :disabled="busy || m === current"
            :aria-current="m === current ? 'true' : undefined"
            @click="changeMap(m)"
          >
            <span class="row-title truncate" dir="auto">{{ bidiSafe(m) }}</span><span
              v-if="m === current"
              class="badge badge-accent row-end"
              >{{ t('map.now') }}</span
            >
          </button>
        </li>
      </ul>
    </section>
    <section>
      <h2 class="list-head">{{ t('map.round') }}</h2>
      <div class="list">
        <button type="button" class="row" :disabled="busy || !online" @click="swap">
          <ArrowLeftRight :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{
            t('map.swap')
          }}</span>
        </button>
        <button type="button" class="row row-danger" :disabled="busy || !online" @click="endRound">
          <Flag :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{ t('map.end') }}</span>
        </button>
      </div>
      <p class="row-sub mx-3.5 mb-0 mt-1.5">{{ t('map.sayHint') }}</p>
    </section>
  </div>
  <div v-else class="grid grid-cols-[1fr_22rem] gap-4">
    <section class="card p-4">
      <h2 class="mb-1 text-lg font-bold">{{ t('map.rotation') }}</h2>
      <p class="mb-1 mt-0 text-muted">
        {{ t('map.current') }}: <strong class="text-text" dir="auto">{{ bidiSafe(current || '–') }}</strong>
      </p>
      <p v-if="online && rotation.length" class="mb-3 mt-0 text-muted">{{ t('map.rotationHint') }}</p>
      <p v-if="!online" class="m-0 text-muted">{{ t('map.offline') }}</p>
      <p v-else-if="!rotation.length" class="m-0 text-muted">{{ t('map.noRotation') }}</p>
      <ul v-else class="m-0 grid list-none gap-2 p-0 sm:grid-cols-2">
        <li v-for="m in rotation" :key="m">
          <button
            type="button"
            class="btn w-full justify-start"
            :class="m === current ? '!border-accent !text-accent-text' : ''"
            :disabled="busy || m === current"
            :aria-current="m === current ? 'true' : undefined"
            @click="changeMap(m)"
          >
            <MapIcon :size="18" aria-hidden="true" /><span class="truncate" dir="auto">{{ bidiSafe(m) }}</span
            ><span v-if="m === current" class="badge badge-accent ms-auto">{{ t('map.now') }}</span>
          </button>
        </li>
      </ul>
    </section>
    <section class="card flex flex-col gap-2 p-4">
      <h2 class="mb-1 text-lg font-bold">{{ t('map.round') }}</h2>
      <button type="button" class="btn justify-start" :disabled="busy || !online" @click="swap">
        <ArrowLeftRight :size="18" aria-hidden="true" />{{ t('map.swap') }}
      </button>
      <button type="button" class="btn btn-outline-danger justify-start" :disabled="busy || !online" @click="endRound">
        <Flag :size="18" aria-hidden="true" />{{ t('map.end') }}
      </button>
      <p class="m-0 mt-1 flex items-start gap-2 text-muted">
        <Megaphone :size="16" class="mt-1 flex-none" aria-hidden="true" />{{ t('map.sayHint') }}
      </p>
    </section>
  </div>
</template>
