<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { computed, ref, toRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  History,
  Info,
  Map as MapIcon,
  MessagesSquare,
  Power,
  ScrollText,
  Settings,
  Terminal,
  Users,
  TriangleAlert,
  X,
} from 'lucide-vue-next'
import { provideServer } from '../lib/serverContext'
import { playersIn } from '../lib/serverList'
import { lazyView } from '../lib/lazyView'
import { Refused } from '../lib/playerActions'
import { runServer } from '../lib/serverRun'
import { errorMessage } from '../i18n'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/auth'
import { useToasts } from '../stores/toast'
import StatePill from '../components/StatePill.vue'
import ServerBadges from '../components/ServerBadges.vue'
import PlayerMeter from '../components/PlayerMeter.vue'
import Dialog from '../components/Dialog.vue'
import Popover from '../components/Popover.vue'
import { vTip } from '../lib/tip'
import { useWide } from '../lib/useMedia'
import { fillScreen, useBareMain, usePageTitle } from '../lib/page'
import { ApiError } from '../api'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const fleet = useFleet()
const auth = useAuth()
const toasts = useToasts()
const id = computed(() => route.params.id as string)
const ctx = provideServer(toRef(() => id.value))

const allTabs = [
  { key: 'players', icon: Users, comp: lazyView(() => import('./server/PlayersTab.vue')), perms: ['servers.view'] },
  { key: 'chat', icon: MessagesSquare, comp: lazyView(() => import('./server/ChatTab.vue')), perms: ['log.view'] },
  { key: 'log', icon: ScrollText, comp: lazyView(() => import('./server/LogTab.vue')), perms: ['log.view'] },
  { key: 'console', icon: Terminal, comp: lazyView(() => import('./server/ConsoleTab.vue')), perms: ['console.run'] },
  { key: 'map', icon: MapIcon, comp: lazyView(() => import('./server/MapTab.vue')), perms: ['map.manage'] },
  {
    key: 'service',
    icon: Power,
    comp: lazyView(() => import('./server/ServiceTab.vue')),
    perms: ['server.runtime', 'server.update'],
  },
  { key: 'history', icon: History, comp: lazyView(() => import('./server/HistoryTab.vue')), perms: ['history.view'] },
  {
    key: 'settings',
    icon: Settings,
    comp: lazyView(() => import('./server/SettingsTab.vue')),
    perms: ['server.settings', 'servers.connection', 'servers.update_command', 'servers.tags', 'servers.delete'],
  },
] as const
// a tab shows when the account holds any of its permissions (the server still enforces)
const holds = (p: string) => auth.can(p, id.value) || auth.canGlobal(p)
const tabs = computed(() => allTabs.filter((x) => x.perms.some(holds)))
/** the hint of an offline or wrong-password server points at the settings, when this account has that tab */
const fixable = computed(
  () => ['offline', 'auth_failed'].includes(s.value?.state ?? '') && tabs.value.some((x) => x.key === 'settings'),
)
const tab = computed(() => tabs.value.find((x) => x.key === route.params.tab) ?? tabs.value[0] ?? allTabs[0])
const s = ctx.summary
const notFound = computed(() => ctx.error.value instanceof ApiError && ctx.error.value.status === 404)

// phone: name in the top bar, the state in one line that opens, four sections in sight and the rest behind "More"
const wide = useWide()
useBareMain(wide)
const details = ref(false)
const moreOpen = ref(false)
const near = computed(() => (tabs.value.length <= 5 ? tabs.value : tabs.value.slice(0, 4)))
const far = computed(() => tabs.value.slice(near.value.length))
const inFar = computed(() => far.value.some((x) => x.key === tab.value.key))
usePageTitle(() => s.value?.name)

watch(
  () => [s.value?.name, tab.value.key],
  () => {
    if (s.value) document.title = `${bidiSafe(s.value.name)} · ${t(`tabs.${tab.value.key}`)} · ${t('app.short')}`
  },
  { immediate: true },
)
// a server removed elsewhere ends this view
watch(
  () => fleet.loaded && !fleet.byId(id.value) && !ctx.detail.value,
  (gone) => {
    if (gone && notFound.value) void router.replace('/')
  },
)

async function cancelPending() {
  try {
    await runServer('cancel_pending', id.value, { bulk: false })
    await ctx.reload()
  } catch (e) {
    toasts.error(e instanceof Refused ? e.message : errorMessage(e))
  }
}
</script>

<template>
  <section v-if="notFound" class="py-16 text-center">
    <h1 class="text-xl sm:text-2xl font-extrabold">{{ t('server.notFound') }}</h1>
    <RouterLink to="/" class="btn btn-primary mt-4 no-underline">{{ t('notFound.back') }}</RouterLink>
  </section>

  <section v-else :class="fillScreen ? 'flex min-h-0 flex-auto flex-col' : ''">
    <template v-if="!wide">
      <h1 class="sr-only">{{ bidiSafe(s?.name) }}</h1>
      <div v-if="s" class="list mb-1 flex-none">
        <button
          type="button"
          class="row row-2"
          :aria-expanded="details"
          aria-controls="srv-details"
          data-testid="server-details"
          @click="details = !details"
        >
          <StatePill :state="s.state" compact />
          <span class="min-w-0 flex-1"
            ><span class="row-title block truncate" dir="auto">{{ bidiSafe(s.map || t(`state.${s.state}`)) }}</span
            ><span class="row-sub flex min-w-0 items-center gap-1.5"
              ><span class="shrink-[100000] truncate" dir="auto">{{
                bidiSafe(s.versionName || t(`state.${s.state}`))
              }}</span
              ><ServerBadges :s="s" hide-version /></span
          ></span>
          <PlayerMeter v-if="s.state === 'online'" :players="playersIn(s)" :max="s.maxPlayers" />
          <ChevronDown
            :size="18"
            class="flex-none text-muted transition-transform"
            :class="details ? 'rotate-180' : ''"
            aria-hidden="true"
          />
        </button>
        <div v-if="details" id="srv-details" class="px-3.5 py-2.5">
          <dl class="m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
            <template v-if="s.serverName && s.serverName !== s.name"
              ><dt class="text-muted">{{ t('fleet.colName') }}</dt>
              <dd class="m-0 min-w-0 break-words" dir="auto">{{ bidiSafe(s.serverName) }}</dd></template
            >
            <dt class="text-muted">{{ t('fleet.colStatus') }}</dt>
            <dd class="m-0">{{ t(`state.${s.state}`) }}</dd>
            <dt class="text-muted">{{ t('server.version') }}</dt>
            <dd class="num m-0" dir="ltr">
              {{ bidiSafe(s.versionName || '–') }}<span v-if="s.build" class="text-muted"> ({{ s.build }})</span>
            </dd>
            <dt class="text-muted">{{ t('server.service') }}</dt>
            <dd class="m-0">{{ s.runtime === 'none' ? t('runtime.noneShort') : t(`service.${s.service}`) }}</dd>
            <template v-if="s.bots"
              ><dt class="text-muted">{{ t('server.bots') }}</dt>
              <dd class="num m-0">{{ s.bots }}</dd></template
            >
          </dl>
          <p v-if="s.tags.length" class="m-0 mt-2 flex flex-wrap gap-1.5">
            <RouterLink
              v-for="x in s.tags"
              :key="x"
              :to="{ path: '/', query: { tag: x } }"
              class="chip no-underline"
              dir="auto"
              >#{{ bidiSafe(x) }}</RouterLink
            >
          </p>
        </div>
        <div v-if="s.pending" class="flex items-center gap-2 py-1.5 ps-3.5 pe-2">
          <span class="row-sub flex-1">{{ t(`pending.${s.pending.kind}Long`) }}</span>
          <button
            v-if="holds(s.pending.kind === 'update' ? 'server.update' : 'server.runtime')"
            type="button"
            class="btn btn-sm"
            @click="cancelPending"
          >
            <X :size="16" aria-hidden="true" />{{ t('service.cancel') }}
          </button>
        </div>
        <div v-if="s.state !== 'online'" class="px-3.5 py-2">
          <p class="row-sub m-0 flex items-start gap-2 !text-warn">
            <TriangleAlert :size="16" class="mt-0.5 flex-none" aria-hidden="true" />{{ t(`server.hint_${s.state}`) }}
          </p>
          <RouterLink
            v-if="fixable"
            :to="`/servers/${id}/settings`"
            replace
            class="btn btn-sm mt-2"
            data-testid="open-settings"
            >{{ t('server.openSettings') }}</RouterLink
          >
        </div>
      </div>
      <div v-else class="skeleton mb-1 h-14" aria-busy="true" />
      <nav
        class="tabs sticky top-[calc(2.75rem+env(safe-area-inset-top))] z-20 -mx-3 mb-3 flex-none bg-bg/95 px-1 backdrop-blur"
        :aria-label="t('server.sections')"
      >
        <RouterLink
          v-for="x in near"
          :key="x.key"
          :to="`/servers/${id}/${x.key}`"
          replace
          :aria-current="tab.key === x.key ? 'page' : undefined"
          ><span class="truncate">{{ t(`tabs.${x.key}`) }}</span></RouterLink
        >
        <button
          v-if="far.length"
          type="button"
          :aria-current="inFar ? 'page' : undefined"
          aria-haspopup="dialog"
          data-testid="tabs-more"
          @click="moreOpen = true"
        >
          <span class="line-clamp-2 min-w-0 text-center leading-tight break-words">{{
            inFar ? t(`tabs.${tab.key}`) : t('common.more')
          }}</span><ChevronDown :size="15" class="flex-none" aria-hidden="true" />
        </button>
      </nav>
      <Dialog v-model="moreOpen" :title="s?.name ?? t('server.sections')">
        <nav class="list" :aria-label="t('server.sections')">
          <RouterLink
            v-for="x in far"
            :key="x.key"
            :to="`/servers/${id}/${x.key}`"
            replace
            class="row"
            :class="tab.key === x.key ? 'row-on' : ''"
            :aria-current="tab.key === x.key ? 'page' : undefined"
            @click="moreOpen = false"
            ><component
              :is="x.icon"
              :size="20"
              class="flex-none"
              :class="tab.key === x.key ? '' : 'text-muted'"
              aria-hidden="true" /><span class="row-title">{{ t(`tabs.${x.key}`) }}</span
            ><ChevronRight :size="18" class="row-end" aria-hidden="true"
          /></RouterLink>
        </nav>
      </Dialog>
    </template>

    <template v-else>
      <!-- Desktop: what the server is in one line, the sections under it; everything else about it behind the info button -->
      <div class="@container z-20 flex-none bg-bg" :class="fillScreen ? '' : 'sticky top-0'">
        <header class="flex h-[40px] items-center gap-[12px] px-4 text-[14px]" data-testid="server-head">
          <RouterLink
            v-tip="t('nav.fleet')"
            to="/"
            class="ctl ctl-icon ctl-ghost -mx-[6px]"
            :aria-label="t('nav.fleet')"
            ><ChevronLeft :size="18" aria-hidden="true"
          /></RouterLink>
          <template v-if="s">
            <h1 class="min-w-[80px] truncate text-[18px] font-bold" :title="bidiSafe(s.name)" dir="auto">
              {{ bidiSafe(s.name) }}
            </h1>
            <StatePill :state="s.state" class="flex-none" />
            <span v-if="s.map" class="hidden min-w-0 truncate text-muted @[760px]:block" :title="bidiSafe(s.map)"
              ><span class="sr-only">{{ t('server.map') }}: </span><bdi>{{ bidiSafe(s.map) }}</bdi></span
            >
            <span v-if="s.state === 'online'" class="flex-none"
              ><PlayerMeter :players="playersIn(s)" :max="s.maxPlayers" /><span
                v-if="s.bots"
                class="num ms-[6px] hidden text-muted @[900px]:inline"
                ><bdi dir="ltr">+{{ s.bots }}</bdi> {{ t('server.bots') }}</span
              ></span
            >
            <span class="flex min-w-0 items-center gap-[6px]"
              ><ServerBadges :s="{ ...s, pending: null }" hide-version
            /></span>
            <span class="ms-auto flex min-w-0 items-center gap-[8px]">
              <template v-if="s.pending"
                ><span class="truncate text-muted" :title="t(`pending.${s.pending.kind}Long`)">{{
                  t(`pending.${s.pending.kind}Long`)
                }}</span>
                <button
                  v-if="holds(s.pending.kind === 'update' ? 'server.update' : 'server.runtime')"
                  type="button"
                  class="ctl"
                  @click="cancelPending"
                >
                  <X :size="16" aria-hidden="true" />{{ t('service.cancel') }}
                </button></template
              >
              <Popover :label="t('server.details')" class="ctl ctl-icon ctl-ghost" data-testid="server-details">
                <template #button><Info :size="18" aria-hidden="true" /></template>
                <dl class="m-0 grid max-w-[420px] grid-cols-[auto_minmax(0,1fr)] gap-x-[16px] gap-y-[6px]">
                  <template v-if="s.serverName && s.serverName !== s.name"
                    ><dt class="text-muted">{{ t('fleet.colName') }}</dt>
                    <dd class="m-0 [overflow-wrap:anywhere]" dir="auto">{{ bidiSafe(s.serverName) }}</dd></template
                  >
                  <dt class="text-muted">{{ t('server.map') }}</dt>
                  <dd class="m-0" dir="auto">{{ bidiSafe(s.map || '–') }}</dd>
                  <dt class="text-muted">{{ t('server.players') }}</dt>
                  <dd class="num m-0">
                    {{ s.playersKnown ? `${s.players}/${s.maxPlayers}` : '–'
                    }}<template v-if="s.bots"
                      >{{ ' ' }}<bdi dir="ltr">+{{ s.bots }}</bdi> {{ t('server.bots') }}</template
                    >
                  </dd>
                  <dt class="text-muted">{{ t('server.version') }}</dt>
                  <dd class="num m-0" dir="ltr">
                    {{ bidiSafe(s.versionName || '–') }}<span v-if="s.build" class="text-muted"> ({{ s.build }})</span>
                  </dd>
                  <dt class="text-muted">{{ t('server.service') }}</dt>
                  <dd class="m-0">{{ s.runtime === 'none' ? t('runtime.noneShort') : t(`service.${s.service}`) }}</dd>
                  <template v-if="s.tags.length"
                    ><dt class="text-muted">{{ t('fleet.colTags') }}</dt>
                    <dd class="m-0 flex flex-wrap gap-[4px]">
                      <RouterLink
                        v-for="x in s.tags"
                        :key="x"
                        :to="{ path: '/', query: { tag: x } }"
                        class="badge no-underline hover:underline"
                        dir="auto"
                        >#{{ bidiSafe(x) }}</RouterLink
                      >
                    </dd></template
                  >
                </dl>
              </Popover>
            </span>
          </template>
          <div v-else class="skeleton h-[20px] w-[320px]" aria-busy="true" />
        </header>
        <div
          v-if="s && s.state !== 'online'"
          class="flex min-h-[40px] items-center gap-[12px] border-t border-border px-4 py-[4px] text-[14px]"
        >
          <p class="m-0 flex min-w-0 items-start gap-[8px] text-warn">
            <TriangleAlert :size="18" class="mt-px flex-none" aria-hidden="true" />{{ t(`server.hint_${s.state}`) }}
          </p>
          <RouterLink v-if="fixable" :to="`/servers/${id}/settings`" replace class="ctl" data-testid="open-settings">{{
            t('server.openSettings')
          }}</RouterLink>
        </div>
        <nav class="dtabs px-[8px]" :aria-label="t('server.sections')">
          <RouterLink
            v-for="x in tabs"
            :key="x.key"
            :to="`/servers/${id}/${x.key}`"
            replace
            :aria-current="tab.key === x.key ? 'page' : undefined"
            ><component :is="x.icon" :size="16" class="hidden flex-none @[1100px]:block" aria-hidden="true" />{{
              t(`tabs.${x.key}`)
            }}</RouterLink
          >
        </nav>
      </div>
    </template>

    <!-- the tables run from side to side, the other sections keep a readable width -->
    <component :is="tab.comp" v-if="!wide || tab.key === 'players' || tab.key === 'history'" :key="tab.key" />
    <div v-else class="max-w-[1500px] px-6 pb-10 pt-4"><component :is="tab.comp" :key="tab.key" /></div>
  </section>
</template>
