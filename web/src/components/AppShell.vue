<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink, RouterView, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ChevronLeft, Eye, EyeOff, X, KeyRound, LogOut, Menu, Moon, RefreshCw, Sun, TriangleAlert, Wifi, WifiOff } from 'lucide-vue-next'
import SourceLink from './SourceLink.vue'
import BrandLogo from './BrandLogo.vue'
import DisplayPrefs from './DisplayPrefs.vue'
import LanguageMenu from './LanguageMenu.vue'
import { usePrefs } from '../stores/prefs'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { useBuild } from '../stores/build'
import { useChatReview, useModerationAccess } from '../stores/chatReview'
import { useWide } from '../lib/useMedia'
import { useNav } from '../lib/nav'
import { customTitle, fillScreen } from '../lib/page'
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
const showBanner = computed(() => pwPending.value && !bannerHidden.value && (wide.value ? route.path !== '/password' : route.path === '/'))
const showDot = computed(() => pwPending.value && (bannerHidden.value || (!wide.value && !showBanner.value)))
function dismissBanner() { dismissReminder(browserStore(), auth.me?.userId ?? ''); dismissedTick.value++ }
const outdatedCount = computed(() => fleet.totals.outdated)

const { enrol, main: nav, tabs, overflow, account, admin } = useNav()
// the number of messages that wait for a decision: asked about once a minute while the page is visible (stores/chatReview.ts)
const review = useChatReview()
const moderation = useModerationAccess()
const openCount = computed(() => review.open ?? 0)
const menuHasOpen = computed(() => overflow.value.some((n) => n.to === '/moderation') && openCount.value > 0)
watch(() => moderation.value && !enrol.value, (on) => { if (on) review.start(); else { review.stop(); review.clear() } }, { immediate: true })
onUnmounted(() => review.stop())
// the phone's top bar: title and "back" come from the route, a page whose title is data sets it itself (lib/page.ts)
const barTitle = computed(() => customTitle.value || (route.path === '/menu/admin' ? t('nav.admin') : route.path === '/menu/display' ? t('menu.displayAndLanguage') : route.meta.title ? t(route.meta.title as string) : ''))
const back = computed(() => (route.path.startsWith('/menu/') ? '/menu' : enrol.value && route.path !== '/menu' ? '/menu' : (route.meta.back as string | undefined)))
// a real step back keeps the list's scroll position and the phone's own back gesture in order
function goBack() { if (String(router.options.history.state.back ?? '').split('?')[0] === back.value) router.back(); else if (back.value) void router.push(back.value) }
const inMenu = computed(() => !tabs.value.some((n) => n.match(route.path)))

function onKey(e: KeyboardEvent) {
  if (e.altKey && !e.ctrlKey && !e.metaKey && e.code === 'KeyP') { e.preventDefault(); prefs.togglePrivacy() }
}
onMounted(() => { window.addEventListener('keydown', onKey); if (!enrol.value) fleet.start() })
// the streams start once the second factor is enrolled (an enrolment-only login may not open them)
watch(enrol, (v) => { if (!v) fleet.start() })
// an update restarts the commander and a phone wakes up: both open the stream anew
watch(() => fleet.status, (s) => { if (s === 'open') void build.check() })
// a server somebody added while this page was open
watch(() => fleet.all, (l) => { void auth.ensureServers(l.map((s) => s.id)) })
onUnmounted(() => { window.removeEventListener('keydown', onKey); fleet.stop() })

async function logout() {
  if (await auth.logout()) await router.replace('/login')
}
</script>

<template>
  <div class="min-h-dvh lg:grid lg:grid-cols-[15rem_1fr]">
    <a href="#main" class="sr-only focus:not-sr-only focus:fixed focus:left-3 focus:top-3 focus:z-[70] focus:rounded-lg focus:bg-accent focus:px-4 focus:py-2 focus:text-accent-fg">{{ t('common.skipToContent') }}</a>

    <!-- Sidebar (desktop) -->
    <aside class="sticky top-0 hidden h-dvh flex-col gap-1 overflow-y-auto [scrollbar-width:thin] border-r border-border bg-surface p-3 lg:flex">
      <RouterLink to="/" class="mb-2 block rounded-xl p-1 no-underline"><BrandLogo class="mx-auto h-auto w-[85%]" /></RouterLink>
      <nav :aria-label="t('nav.primary')" class="flex flex-col gap-0.5">
        <RouterLink v-for="n in nav" :key="n.to" :to="n.to" class="flex items-center gap-3 rounded-xl px-3 py-1.5 font-semibold no-underline hover:bg-surface-2 pointer-coarse:py-2.5"
          :class="n.match(route.path) ? 'bg-surface-3 text-text' : 'text-muted'" :aria-current="n.match(route.path) ? 'page' : undefined">
          <component :is="n.icon" :size="20" class="flex-none" aria-hidden="true" /><span class="min-w-0 break-words">{{ t(n.key) }}</span>
          <span v-if="n.to === '/updates' && outdatedCount" class="badge badge-warn ml-auto num">{{ outdatedCount }}</span>
          <span v-if="n.to === '/moderation' && openCount" class="badge badge-accent ml-auto num" data-testid="moderation-count"><span class="sr-only">{{ t('moderation.openCount', openCount) }}</span><span aria-hidden="true">{{ openCount }}</span></span>
        </RouterLink>
      </nav>
      <nav v-if="admin.length" :aria-label="t('nav.admin')" class="mt-1.5 flex flex-col gap-0.5 border-t border-border pt-1.5">
        <p class="m-0 px-3 text-sm font-semibold uppercase tracking-wide text-muted" aria-hidden="true">{{ t('nav.admin') }}</p>
        <RouterLink v-for="n in admin" :key="n.to" :to="n.to" class="flex items-center gap-3 rounded-xl px-3 py-1.5 font-semibold no-underline hover:bg-surface-2 pointer-coarse:py-2.5"
          :class="n.match(route.path) ? 'bg-surface-3 text-text' : 'text-muted'" :aria-current="n.match(route.path) ? 'page' : undefined">
          <component :is="n.icon" :size="20" class="flex-none" aria-hidden="true" /><span class="min-w-0 break-words">{{ t(n.key) }}</span>
        </RouterLink>
      </nav>
      <nav :aria-label="t('nav.account')" class="mt-1.5 flex flex-col gap-0.5 border-t border-border pt-1.5">
        <RouterLink v-for="n in account" :key="n.to" :to="n.to" class="flex items-center gap-3 rounded-xl px-3 py-1.5 font-semibold no-underline hover:bg-surface-2 pointer-coarse:py-2.5"
          :class="n.match(route.path) ? 'bg-surface-3 text-text' : 'text-muted'" :aria-current="n.match(route.path) ? 'page' : undefined" :data-testid="`nav-${n.to.replace(/\W+/g, '-').slice(1)}`">
          <component :is="n.icon" :size="20" class="flex-none" aria-hidden="true" /><span class="min-w-0 break-words">{{ t(n.key) }}</span>
        </RouterLink>
      </nav>
      <div class="mt-auto flex flex-col gap-1.5 border-t border-border pt-2">
        <p class="m-0 truncate text-muted" data-testid="signed-in-d">{{ t('menu.signedInAs', { name: auth.username }) }}</p>
        <LanguageMenu id="lang-d" placement="up" block />
        <details class="rounded-xl border border-border px-3 py-1" data-testid="display-prefs-d">
          <summary class="flex min-h-[var(--tap)] cursor-pointer items-center font-semibold">{{ t('menu.display') }}</summary>
          <div class="pb-2"><DisplayPrefs id-prefix="dp-d" /></div>
        </details>
        <div class="flex gap-2">
          <button type="button" class="btn flex-1" :aria-label="prefs.theme === 'dark' ? t('menu.themeLight') : t('menu.themeDark')" @click="prefs.toggleTheme()">
            <Sun v-if="prefs.theme === 'dark'" :size="18" aria-hidden="true" /><Moon v-else :size="18" aria-hidden="true" />
          </button>
          <RouterLink to="/password" class="btn relative flex-1 no-underline" :aria-label="showDot ? `${t('menu.password')} (${t('password.reminder')})` : t('menu.password')" :title="t('menu.password')" data-testid="password-link-d"><KeyRound :size="18" aria-hidden="true" /><span v-if="showDot" class="absolute right-2 top-2 h-2.5 w-2.5 rounded-full bg-accent" aria-hidden="true" data-testid="password-dot" /></RouterLink>
          <button type="button" class="btn flex-1" :aria-label="t('menu.logout')" :title="t('menu.logout')" @click="logout"><LogOut :size="18" aria-hidden="true" /></button>
        </div>
        <SourceLink />
      </div>
    </aside>

    <div class="min-w-0" :class="fillScreen ? 'flex h-dvh flex-col overflow-hidden' : ''">
      <!-- Top bar. Phone: back, title, the page's own actions (PageHeader) and privacy in one line of 44 px. -->
      <header class="sticky top-0 z-30 border-b border-border bg-bg/90 pt-[env(safe-area-inset-top)] backdrop-blur">
        <div class="flex h-11 items-center gap-1 px-2 lg:h-14 lg:gap-2 lg:px-6">
          <RouterLink v-if="back && !wide" :to="back" class="btn btn-ghost btn-icon flex-none text-accent-text no-underline" :aria-label="t('common.back')" data-testid="bar-back" @click.capture.prevent="goBack"><ChevronLeft :size="26" aria-hidden="true" /></RouterLink>
          <RouterLink v-if="route.path === '/'" to="/" class="flex items-center pl-1 no-underline lg:hidden"><BrandLogo class="h-9 w-auto" /></RouterLink>
          <p v-else class="m-0 min-w-0 flex-1 truncate text-[17px] font-bold lg:hidden" :class="back ? '' : 'pl-2'" aria-hidden="true" data-testid="bar-title">{{ barTitle }}</p>
          <div class="flex-1" :class="route.path === '/' ? '' : 'max-lg:hidden'" />
          <span class="hidden items-center gap-1.5 text-muted lg:inline-flex" :title="fleet.status === 'open' ? t('live.on') : t('live.reconnecting')">
            <Wifi v-if="fleet.status === 'open'" :size="16" class="text-ok" aria-hidden="true" /><WifiOff v-else :size="16" class="text-warn" aria-hidden="true" />
            {{ fleet.status === 'open' ? t('live.on') : t('live.reconnecting') }}
          </span>
          <span v-if="fleet.status !== 'open' && !enrol" class="mx-1 lg:hidden"><WifiOff :size="18" class="text-warn" :aria-label="t('live.reconnecting')" role="img" /></span>
          <div id="page-actions" class="flex flex-none items-center gap-1 lg:hidden" />
          <!-- phone: the switch is in the menu, with its name; here only the sign that it is on -->
          <button v-if="wide || prefs.privacy" type="button" class="btn max-lg:!px-0" :class="prefs.privacy ? 'btn-ok' : ''" :aria-pressed="prefs.privacy" :aria-label="prefs.privacy ? t('privacy.on') : t('privacy.off')" :title="t('privacy.shortcut')" data-testid="privacy-toggle" @click="prefs.togglePrivacy()">
            <EyeOff v-if="prefs.privacy" :size="20" aria-hidden="true" /><Eye v-else :size="20" aria-hidden="true" />
            <span class="max-lg:hidden">{{ prefs.privacy ? t('privacy.on') : t('privacy.off') }}</span>
          </button>
        </div>
      </header>

      <div v-if="build.updated" class="flex items-center gap-2 bg-surface-3 px-3 py-1.5 lg:px-4" role="status" data-testid="new-version">
        <RefreshCw :size="18" class="flex-none text-info" aria-hidden="true" /><span class="flex-1 font-semibold">{{ t('common.newVersion') }}</span>
        <button type="button" class="btn btn-sm" @click="build.reload()">{{ t('common.loadNew') }}</button>
      </div>
      <div v-if="showBanner" class="flex items-center gap-1 bg-[color-mix(in_srgb,var(--warn-text)_18%,var(--bg))] pr-2 text-warn" data-testid="initial-password-banner">
        <RouterLink to="/password" class="flex min-w-0 flex-1 items-center gap-2 px-3 py-1.5 font-semibold no-underline lg:gap-3 lg:px-4 lg:py-2">
          <TriangleAlert :size="18" class="flex-none" aria-hidden="true" /><span class="flex-1 max-lg:text-[13px] max-lg:leading-tight">{{ t('password.banner') }}</span><span class="hidden underline sm:inline">{{ t('password.bannerAction') }}</span>
        </RouterLink>
        <button type="button" class="btn btn-ghost btn-icon flex-none" :aria-label="t('password.bannerDismiss')" :title="t('password.bannerDismiss')" data-testid="initial-password-dismiss" @click="dismissBanner"><X :size="18" aria-hidden="true" /></button>
      </div>

      <main id="main" class="mx-auto w-full max-w-[1500px] px-3 pt-3 lg:px-6 lg:pb-10 lg:pt-4" :class="fillScreen ? 'flex min-h-0 flex-auto flex-col pb-[calc(50px+.5rem+env(safe-area-inset-bottom))]' : 'pb-[calc(4.5rem+env(safe-area-inset-bottom))]'" tabindex="-1">
        <RouterView v-slot="{ Component }"><Suspense><component :is="Component" /></Suspense></RouterView>
      </main>
    </div>

    <!-- Tab bar (phone/tablet) -->
    <nav :aria-label="t('nav.primary')" class="fixed inset-x-0 bottom-0 z-40 grid border-t border-border bg-surface/95 pb-[env(safe-area-inset-bottom)] backdrop-blur lg:hidden" :style="{ gridTemplateColumns: `repeat(${tabs.length + 1}, minmax(0, 1fr))` }">
      <RouterLink v-for="n in tabs" :key="n.to" :to="n.to" class="flex h-[50px] flex-col items-center justify-center gap-0.5 text-[12px] font-semibold leading-none no-underline max-[360px]:text-[10.5px]"
        :class="n.match(route.path) ? 'text-accent-text' : 'text-muted'" :aria-current="n.match(route.path) ? 'page' : undefined">
        <span class="relative"><component :is="n.icon" :size="22" aria-hidden="true" /><span v-if="n.to === '/updates' && outdatedCount" class="absolute -right-3.5 -top-1.5 rounded-full bg-accent px-1.5 text-[12px] font-bold leading-4 text-accent-fg num">{{ outdatedCount }}</span><span v-if="n.to === '/moderation' && openCount" class="absolute -right-4 -top-1.5 rounded-full bg-accent px-1.5 text-[12px] font-bold leading-4 text-accent-fg num" data-testid="moderation-count"><span class="sr-only">{{ t('moderation.openCount', openCount) }}</span><span aria-hidden="true">{{ openCount > 99 ? '99+' : openCount }}</span></span></span>{{ t(n.short ?? n.key) }}
      </RouterLink>
      <RouterLink to="/menu" class="flex h-[50px] flex-col items-center justify-center gap-0.5 text-[12px] font-semibold leading-none no-underline max-[360px]:text-[10.5px]" :class="inMenu ? 'text-accent-text' : 'text-muted'" :aria-current="inMenu ? 'page' : undefined" data-testid="tab-menu">
        <span class="relative"><Menu :size="22" aria-hidden="true" /><span v-if="showDot || menuHasOpen" class="absolute -right-1 -top-0.5 h-2.5 w-2.5 rounded-full bg-accent" aria-hidden="true" /></span>{{ t('nav.menu') }}<span v-if="showDot" class="sr-only"> ({{ t('password.reminder') }})</span>
      </RouterLink>
    </nav>
  </div>
</template>
