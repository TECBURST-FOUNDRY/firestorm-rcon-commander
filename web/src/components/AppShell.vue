<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ChevronLeft,
  Eye,
  EyeOff,
  X,
  Keyboard,
  LogOut,
  Menu,
  Moon,
  PanelLeft,
  RefreshCw,
  Server,
  Sun,
  TriangleAlert,
  WifiOff,
} from 'lucide-vue-next'
import AppSidebar from './AppSidebar.vue'
import BrandLogo from './BrandLogo.vue'
import CommandPalette from './CommandPalette.vue'
import { usePrefs } from '../stores/prefs'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { useBuild } from '../stores/build'
import { useSidebarRoom, useWide } from '../lib/useMedia'
import { useNav } from '../lib/nav'
import { bareMain, customTitle, fillScreen } from '../lib/page'
import { letterKeys, useCommands, useShortcutKeys } from '../lib/shortcuts'
import { sidebarCollapsed } from '../lib/sidebar'
import { vTip } from '../lib/tip'
import { browserStore, dismissReminder, isReminderDismissed } from '../lib/pwReminder'

const { t } = useI18n()
const prefs = usePrefs()
const auth = useAuth()
const fleet = useFleet()
const build = useBuild()
const route = useRoute()
const router = useRouter()
const wide = useWide()
// the generated-password banner can be closed (per browser and user); a quiet dot in the menus stays until the password changes
const dismissedTick = ref(0)
const pwPending = computed(() => !!auth.me?.initialPassword)
const bannerHidden = computed(() => (dismissedTick.value, isReminderDismissed(browserStore(), auth.me?.userId ?? '')))
// a phone shows it on the first page only and the dot everywhere else: the line costs every page a row
const showBanner = computed(
  () => pwPending.value && !bannerHidden.value && (wide.value ? route.path !== '/password' : route.path === '/'),
)
const showDot = computed(() => pwPending.value && (bannerHidden.value || (!wide.value && !showBanner.value)))
function dismissBanner() {
  dismissReminder(browserStore(), auth.me?.userId ?? '')
  dismissedTick.value++
}
const outdatedCount = computed(() => fleet.totals.outdated)

const { enrol, main: nav, account, admin } = useNav()
const room = useSidebarRoom()
const palette = ref<InstanceType<typeof CommandPalette>>()
// the phone's top bar: title and "back" come from the route, a page whose title is data sets it itself (lib/page.ts)
const barTitle = computed(
  () =>
    customTitle.value ||
    (route.path === '/menu/admin'
      ? t('nav.admin')
      : route.path === '/menu/display'
        ? t('menu.displayAndLanguage')
        : route.meta.title
          ? t(route.meta.title as string)
          : ''),
)
const back = computed(() =>
  route.path.startsWith('/menu/')
    ? '/menu'
    : enrol.value && route.path !== '/menu'
      ? '/menu'
      : (route.meta.back as string | undefined),
)
// a real step back keeps the list's scroll position and the phone's own back gesture in order
function goBack() {
  if (((router.options.history.state.back as string | null) ?? '').split('?')[0] === back.value) router.back()
  else if (back.value) void router.push(back.value)
}
const inMenu = computed(() => !nav.value.some((n) => n.match(route.path)))

useShortcutKeys()
// the one shortcut a phone with a keyboard has too; it works while typing: it hides what a running stream shows
useCommands(() => [
  {
    id: 'privacy',
    group: 'actions',
    label: t('privacy.modeHint'),
    icon: prefs.privacy ? EyeOff : Eye,
    keys: 'alt+p',
    always: true,
    run: () => prefs.togglePrivacy(),
  },
])
useCommands(() =>
  !wide.value
    ? []
    : [
        {
          id: 'palette',
          group: 'actions',
          label: t('palette.title'),
          keys: 'mod+k',
          inSearch: true,
          run: () => palette.value?.show(),
        },
        {
          id: 'keys',
          group: 'actions',
          label: t('palette.keys'),
          icon: Keyboard,
          keys: '?',
          run: () => palette.value?.show(true),
        },
        ...[...nav.value, ...account.value, ...admin.value].map((n) => ({
          id: n.to,
          group: 'nav' as const,
          label: t(n.key),
          icon: n.icon,
          run: () => void router.push(n.to),
        })),
        ...fleet.all.map((s) => ({
          id: `server-${s.id}`,
          group: 'server' as const,
          label: s.name,
          icon: Server,
          run: () => void router.push(`/servers/${s.id}`),
        })),
        ...(room.value
          ? [
              {
                id: 'sidebar',
                group: 'actions' as const,
                label: sidebarCollapsed.value ? t('nav.expand') : t('nav.collapse'),
                icon: PanelLeft,
                keys: 'mod+b',
                run: () => {
                  sidebarCollapsed.value = !sidebarCollapsed.value
                },
              },
            ]
          : []),
        {
          id: 'theme',
          group: 'actions',
          label: prefs.theme === 'dark' ? t('menu.themeLight') : t('menu.themeDark'),
          icon: prefs.theme === 'dark' ? Sun : Moon,
          run: () => prefs.toggleTheme(),
        },
        {
          id: 'letters',
          group: 'actions',
          label: letterKeys.value ? t('palette.lettersOff') : t('palette.lettersOn'),
          icon: Keyboard,
          run: () => {
            letterKeys.value = !letterKeys.value
          },
        },
        { id: 'logout', group: 'actions', label: t('menu.logout'), icon: LogOut, run: () => void logout() },
      ],
)
onMounted(() => {
  if (!enrol.value) fleet.start()
})
// the streams start once the second factor is enrolled (an enrolment-only login may not open them)
watch(enrol, (v) => {
  if (!v) fleet.start()
})
// an update restarts the commander and a phone wakes up: both open the stream anew
watch(
  () => fleet.status,
  (s) => {
    if (s === 'open') void build.check()
  },
)
// a server somebody added while this page was open
watch(
  () => fleet.all,
  (l) => {
    void auth.ensureServers(l.map((s) => s.id))
  },
)
onUnmounted(() => fleet.stop())

async function logout() {
  if (await auth.logout()) await router.replace('/login')
}
</script>

<template>
  <div class="min-h-dvh lg:grid lg:grid-cols-[auto_minmax(0,1fr)]">
    <a
      href="#main"
      class="sr-only focus:not-sr-only focus:fixed focus:start-3 focus:top-3 focus:z-[70] focus:rounded-lg focus:bg-accent focus:px-4 focus:py-2 focus:text-accent-fg"
      >{{ t('common.skipToContent') }}</a
    >

    <AppSidebar v-if="wide" :reminder="showDot" @logout="logout" @palette="palette?.show()" />
    <CommandPalette v-if="wide" ref="palette" />

    <div
      class="min-w-0 lg:flex lg:min-h-dvh lg:flex-col"
      :class="fillScreen ? 'flex h-dvh flex-col overflow-hidden' : ''"
    >
      <!-- Top bar of the phone: back, title, the page's own actions (PageHeader) and privacy in one line of 44 px. -->
      <header
        v-if="!wide"
        class="sticky top-0 z-30 border-b border-border bg-bg/90 pt-[env(safe-area-inset-top)] backdrop-blur"
      >
        <div class="flex h-11 items-center gap-1 px-2">
          <RouterLink
            v-if="back"
            :to="back"
            class="btn btn-ghost btn-icon flex-none text-accent-text no-underline"
            :aria-label="t('common.back')"
            data-testid="bar-back"
            @click.capture.prevent="goBack"
            ><ChevronLeft :size="26" aria-hidden="true"
          /></RouterLink>
          <RouterLink v-if="route.path === '/'" to="/" class="flex items-center ps-1 no-underline"
            ><BrandLogo class="h-9 w-auto"
          /></RouterLink>
          <p
            v-else
            class="m-0 line-clamp-2 min-w-0 flex-1 text-[17px] leading-tight font-bold break-words"
            :class="back ? '' : 'ps-2'"
            aria-hidden="true"
            data-testid="bar-title"
          >
            {{ barTitle }}
          </p>
          <div class="flex-1" v-if="route.path === '/'" />
          <span v-if="fleet.status !== 'open' && !enrol" class="mx-1"
            ><WifiOff :size="18" class="text-warn" :aria-label="t('live.reconnecting')" role="img"
          /></span>
          <div id="page-actions" class="flex flex-none items-center gap-1" />
          <!-- phone: the switch is in the menu, with its name; here only the sign that it is on -->
          <button
            v-if="prefs.privacy"
            type="button"
            class="btn btn-ok !px-0"
            aria-pressed="true"
            :aria-label="t('privacy.on')"
            :title="t('privacy.shortcut')"
            data-testid="privacy-toggle"
            @click="prefs.togglePrivacy()"
          >
            <EyeOff :size="20" aria-hidden="true" />
          </button>
        </div>
      </header>

      <div
        v-if="!wide && build.updated"
        class="flex items-center gap-2 bg-surface-3 px-3 py-1.5"
        role="status"
        data-testid="new-version"
      >
        <RefreshCw :size="18" class="flex-none text-info" aria-hidden="true" /><span class="flex-1 font-semibold">{{
          t('common.newVersion')
        }}</span>
        <button type="button" class="btn btn-sm" @click="build.reload()">{{ t('common.loadNew') }}</button>
      </div>
      <div
        v-if="!wide && showBanner"
        class="flex items-center gap-1 bg-[color-mix(in_srgb,var(--warn-text)_18%,var(--bg))] pe-2 text-warn"
        data-testid="initial-password-banner"
      >
        <RouterLink
          to="/password"
          class="flex min-w-0 flex-1 items-center gap-2 px-3 py-1.5 font-semibold no-underline"
        >
          <TriangleAlert :size="18" class="flex-none" aria-hidden="true" /><span
            class="flex-1 text-[13px] leading-tight"
            >{{ t('password.banner') }}</span
          ><span class="hidden underline sm:inline">{{ t('password.bannerAction') }}</span>
        </RouterLink>
        <button
          type="button"
          class="btn btn-ghost btn-icon flex-none"
          :aria-label="t('password.bannerDismiss')"
          :title="t('password.bannerDismiss')"
          data-testid="initial-password-dismiss"
          @click="dismissBanner"
        >
          <X :size="18" aria-hidden="true" />
        </button>
      </div>

      <main
        id="main"
        class="w-full"
        :class="
          wide
            ? [
                bareMain ? '' : 'mx-auto max-w-[1500px] px-6 pb-10 pt-4',
                fillScreen ? 'flex min-h-0 flex-auto flex-col' : 'flex-auto',
              ]
            : fillScreen
              ? 'px-3 pt-3 mx-auto flex min-h-0 flex-auto flex-col pb-[calc(50px+.5rem+env(safe-area-inset-bottom))]'
              : 'px-3 pt-3 mx-auto pb-[calc(4.5rem+env(safe-area-inset-bottom))]'
        "
        tabindex="-1"
      >
        <RouterView v-slot="{ Component }"
          ><Suspense><component :is="Component" /></Suspense
        ></RouterView>
      </main>

      <!-- Desktop: notices stand at the lower edge, so that they do not push the page down -->
      <div
        v-if="wide && (build.updated || showBanner)"
        class="sticky bottom-0 z-30 flex-none text-[14px] font-semibold"
      >
        <div
          v-if="build.updated"
          class="flex h-[40px] items-center gap-2 border-t border-border bg-surface-3 px-4"
          role="status"
          data-testid="new-version"
        >
          <RefreshCw :size="18" class="flex-none text-info" aria-hidden="true" /><span class="min-w-0 truncate">{{
            t('common.newVersion')
          }}</span>
          <button type="button" class="ctl" @click="build.reload()">{{ t('common.loadNew') }}</button>
        </div>
        <div
          v-if="showBanner"
          class="flex h-[40px] items-center gap-2 bg-[color-mix(in_srgb,var(--warn-text)_18%,var(--bg))] px-4 text-warn"
          data-testid="initial-password-banner"
        >
          <TriangleAlert :size="18" class="flex-none" aria-hidden="true" /><span
            class="min-w-0 truncate"
            :title="t('password.banner')"
            >{{ t('password.banner') }}</span
          >
          <RouterLink to="/password" class="flex-none underline">{{ t('password.bannerAction') }}</RouterLink>
          <button
            v-tip="t('password.bannerDismiss')"
            type="button"
            class="ctl ctl-icon ctl-ghost ms-auto"
            :aria-label="t('password.bannerDismiss')"
            data-testid="initial-password-dismiss"
            @click="dismissBanner"
          >
            <X :size="18" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>

    <!-- Tab bar (phone/tablet) -->
    <nav
      v-if="!wide"
      :aria-label="t('nav.primary')"
      class="fixed inset-x-0 bottom-0 z-40 grid border-t border-border bg-surface/95 pb-[env(safe-area-inset-bottom)] backdrop-blur"
      :style="{ gridTemplateColumns: `repeat(${nav.length + 1}, minmax(0, 1fr))` }"
    >
      <RouterLink
        v-for="n in nav"
        :key="n.to"
        :to="n.to"
        class="flex h-[50px] flex-col items-center justify-center gap-0.5 text-[12px] font-semibold leading-none no-underline max-[375px]:text-[11px]"
        :class="n.match(route.path) ? 'text-accent-text' : 'text-muted'"
        :aria-current="n.match(route.path) ? 'page' : undefined"
      >
        <span class="relative"
          ><component :is="n.icon" :size="22" aria-hidden="true" /><span
            v-if="n.to === '/updates' && outdatedCount"
            class="absolute -end-3.5 -top-1.5 rounded-full bg-accent px-1.5 text-[12px] font-bold leading-4 text-accent-fg num"
            >{{ outdatedCount }}</span
          ></span
        >{{ t(n.key) }}
      </RouterLink>
      <RouterLink
        to="/menu"
        class="flex h-[50px] flex-col items-center justify-center gap-0.5 text-[12px] font-semibold leading-none no-underline max-[375px]:text-[11px]"
        :class="inMenu ? 'text-accent-text' : 'text-muted'"
        :aria-current="inMenu ? 'page' : undefined"
        data-testid="tab-menu"
      >
        <span class="relative"
          ><Menu :size="22" aria-hidden="true" /><span
            v-if="showDot"
            class="absolute -end-1 -top-0.5 h-2.5 w-2.5 rounded-full bg-accent"
            aria-hidden="true" /></span
        >{{ t('nav.menu') }}<span v-if="showDot" class="sr-only"> ({{ t('password.reminder') }})</span>
      </RouterLink>
    </nav>
  </div>
</template>
