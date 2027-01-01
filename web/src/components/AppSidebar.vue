<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The sidebar from 1024 px: a rail of icons below 1280 px, above that with texts and collapsible to the rail. The
// destinations scroll when the window is low; the footer always stays in sight.
import { bidiSafe } from '../i18n/bidi'
import { computed } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  CircleUserRound,
  Eye,
  EyeOff,
  KeyRound,
  LogOut,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Sun,
  Wifi,
  WifiOff,
} from 'lucide-vue-next'
import BrandLogo from './BrandLogo.vue'
import DisplayPrefs from './DisplayPrefs.vue'
import LanguageMenu from './LanguageMenu.vue'
import Popover from './Popover.vue'
import SourceLink from './SourceLink.vue'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { usePrefs } from '../stores/prefs'
import { useNav } from '../lib/nav'
import { sidebarCollapsed } from '../lib/sidebar'
import { useSidebarRoom } from '../lib/useMedia'
import { caps, isMac } from '../lib/shortcuts'
import { vTip } from '../lib/tip'
import { iso } from '../i18n'

/** `reminder`: the generated password is still in use and its banner was closed. */
defineProps<{ reminder: boolean }>()
const emit = defineEmits<{ logout: []; palette: [] }>()
const { t } = useI18n()
const route = useRoute()
const auth = useAuth()
const fleet = useFleet()
const prefs = usePrefs()
const { main, admin, account } = useNav()
const room = useSidebarRoom()
const rail = computed(() => !room.value || sidebarCollapsed.value)
const groups = computed(() =>
  [
    { key: 'nav.primary', items: main.value },
    { key: 'nav.admin', items: admin.value },
    { key: 'nav.account', items: account.value },
  ].filter((g) => g.items.length),
)
const live = computed(() => (fleet.status === 'open' ? t('live.on') : t('live.reconnecting')))
const paletteKeys = computed(() => caps('mod+k', isMac, (k) => t(`keys.${k}`)).join(isMac ? '' : '+'))
const badge = (to: string) => (to === '/updates' ? fleet.totals.outdated : 0)
</script>

<template>
  <aside
    class="sticky top-0 flex h-dvh flex-col border-e border-border bg-surface"
    :class="rail ? 'w-[56px]' : 'w-[224px]'"
    data-testid="sidebar"
  >
    <div class="flex h-[40px] flex-none items-center gap-1 px-[12px]">
      <RouterLink
        v-tip.end="rail ? t('app.name') : undefined"
        to="/"
        class="flex min-w-0 flex-1 items-center rounded-lg no-underline"
        ><BrandLogo v-if="!rail" class="h-[32px] w-auto" /><img
          v-else
          src="/brand/icon-192.png"
          width="32"
          height="32"
          class="block h-[32px] w-[32px]"
          :alt="t('app.name')"
      /></RouterLink>
      <button
        v-if="room && !rail"
        v-tip.end="t('nav.collapse')"
        type="button"
        class="ctl ctl-icon ctl-ghost text-muted"
        :aria-label="t('nav.collapse')"
        data-testid="sidebar-toggle"
        @click="sidebarCollapsed = true"
      >
        <PanelLeftClose :size="18" aria-hidden="true" />
      </button>
    </div>
    <div class="flex flex-none flex-col px-[12px] pb-[6px]">
      <button
        v-if="room && rail"
        v-tip.end="t('nav.expand')"
        type="button"
        class="side justify-center !px-0"
        :aria-label="t('nav.expand')"
        data-testid="sidebar-toggle"
        @click="sidebarCollapsed = false"
      >
        <PanelLeftOpen :size="18" aria-hidden="true" />
      </button>
      <button
        v-tip.end="rail ? `${t('palette.title')} (${iso(paletteKeys)})` : undefined"
        type="button"
        class="side"
        :class="rail ? 'justify-center !px-0' : 'border border-border-strong'"
        :aria-label="t('palette.title')"
        aria-haspopup="dialog"
        data-testid="palette-open"
        @click="emit('palette')"
      >
        <Search :size="18" class="flex-none" aria-hidden="true" /><template v-if="!rail"
          ><span class="min-w-0 flex-1 truncate">{{ t('palette.title') }}</span
          ><span class="flex-none font-normal" aria-hidden="true" dir="ltr">{{ paletteKeys }}</span></template
        >
      </button>
    </div>

    <div class="flex min-h-0 flex-auto flex-col gap-[6px] overflow-y-auto px-[12px] [scrollbar-width:thin]">
      <nav
        v-for="(g, i) in groups"
        :key="g.key"
        :aria-label="t(g.key)"
        class="flex flex-col gap-[2px]"
        :class="i ? 'border-t border-border pt-[6px]' : ''"
      >
        <RouterLink
          v-for="n in g.items"
          :key="n.to"
          v-tip.end="rail ? t(n.key) : undefined"
          :to="n.to"
          class="side"
          :class="rail ? 'justify-center !px-0' : ''"
          :aria-current="n.match(route.path) ? 'page' : undefined"
          :aria-label="badge(n.to) ? `${t(n.key)}: ${badge(n.to)}` : t(n.key)"
          :data-testid="`nav-${n.to.replace(/\W+/g, '-').slice(1) || 'fleet'}`"
        >
          <component :is="n.icon" :size="18" class="flex-none" aria-hidden="true" /><span
            v-if="!rail"
            class="min-w-0 truncate"
            >{{ t(n.key) }}</span
          >
          <template v-if="badge(n.to)"
            ><span v-if="!rail" class="badge badge-warn num ms-auto" aria-hidden="true">{{ badge(n.to) }}</span
            ><span
              v-else
              class="absolute end-[3px] top-[3px] h-[8px] w-[8px] rounded-full bg-accent"
              aria-hidden="true"
          /></template>
        </RouterLink>
      </nav>
    </div>

    <div
      class="flex flex-none flex-col gap-[2px] border-t border-border px-[12px] py-[6px]"
      data-testid="sidebar-footer"
    >
      <p
        v-tip.end="rail ? live : undefined"
        class="m-0 flex h-[24px] items-center gap-[10px] text-[14px] text-muted"
        :class="rail ? 'justify-center' : 'px-[10px]'"
        role="status"
      >
        <Wifi v-if="fleet.status === 'open'" :size="18" class="flex-none text-ok" aria-hidden="true" /><WifiOff
          v-else
          :size="18"
          class="flex-none text-warn"
          aria-hidden="true"
        /><span :class="rail ? 'sr-only' : 'truncate'">{{ live }}</span>
      </p>
      <button
        v-tip.end="t('privacy.shortcut')"
        type="button"
        class="side"
        :class="rail ? 'justify-center !px-0' : ''"
        :aria-pressed="prefs.privacy"
        :aria-label="t('privacy.mode')"
        data-testid="privacy-toggle"
        @click="prefs.togglePrivacy()"
      >
        <EyeOff v-if="prefs.privacy" :size="18" class="flex-none" aria-hidden="true" /><Eye
          v-else
          :size="18"
          class="flex-none"
          aria-hidden="true"
        /><span v-if="!rail" class="truncate">{{ prefs.privacy ? t('privacy.on') : t('privacy.off') }}</span>
      </button>
      <Popover
        :label="t('menu.displayAndLanguage')"
        side="end"
        class="side"
        :class="rail ? 'justify-center !px-0' : ''"
        :plain="!rail"
        data-testid="display-prefs-d"
      >
        <template #button
          ><CircleUserRound :size="18" class="flex-none" aria-hidden="true" /><span
            v-if="!rail"
            class="min-w-0 truncate"
            data-testid="signed-in-d"
            dir="auto"
            >{{ bidiSafe(auth.username) }}</span
          ></template
        >
        <div class="flex w-[280px] flex-col gap-3">
          <p class="m-0 text-muted [overflow-wrap:anywhere]">{{ t('menu.signedInAs', { name: auth.username }) }}</p>
          <DisplayPrefs id-prefix="dp-d" />
          <div>
            <p class="label m-0">{{ t('menu.language') }}</p>
            <LanguageMenu id="lang-d" placement="up" block />
          </div>
          <SourceLink />
        </div>
      </Popover>
      <div class="flex gap-[2px]" :class="rail ? 'flex-col' : ''">
        <button
          v-tip.end="prefs.theme === 'dark' ? t('menu.themeLight') : t('menu.themeDark')"
          type="button"
          class="side flex-1 justify-center !px-0"
          :class="rail ? '!flex-none' : ''"
          :aria-label="prefs.theme === 'dark' ? t('menu.themeLight') : t('menu.themeDark')"
          @click="prefs.toggleTheme()"
        >
          <Sun v-if="prefs.theme === 'dark'" :size="18" aria-hidden="true" /><Moon
            v-else
            :size="18"
            aria-hidden="true"
          />
        </button>
        <RouterLink
          v-tip.end="t('menu.password')"
          to="/password"
          class="side flex-1 justify-center !px-0"
          :class="rail ? '!flex-none' : ''"
          :aria-current="route.path === '/password' ? 'page' : undefined"
          :aria-label="reminder ? `${t('menu.password')} (${t('password.reminder')})` : t('menu.password')"
          data-testid="password-link-d"
          ><KeyRound :size="18" aria-hidden="true" /><span
            v-if="reminder"
            class="absolute end-[6px] top-[4px] h-[8px] w-[8px] rounded-full bg-accent"
            aria-hidden="true"
            data-testid="password-dot"
        /></RouterLink>
        <button
          v-tip.end="t('menu.logout')"
          type="button"
          class="side flex-1 justify-center !px-0"
          :class="rail ? '!flex-none' : ''"
          :aria-label="t('menu.logout')"
          @click="emit('logout')"
        >
          <LogOut :size="18" aria-hidden="true" />
        </button>
      </div>
    </div>
  </aside>
</template>
