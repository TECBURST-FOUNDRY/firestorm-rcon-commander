<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The phone's fourth tab: a short list of groups, each opening its own page (/menu/admin, /menu/display). Real pages, so
// that the back gesture works and nothing depends on an overlay. The desktop has all of this in the sidebar.
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ChevronRight, EyeOff, KeyRound, LogOut, ShieldCheck, SlidersHorizontal } from 'lucide-vue-next'
import DisplayPrefs from '../components/DisplayPrefs.vue'
import LanguageMenu from '../components/LanguageMenu.vue'
import SourceLink from '../components/SourceLink.vue'
import { useNav } from '../lib/nav'
import { usePrefs } from '../stores/prefs'
import { useAuth } from '../stores/auth'
import { useChatReview } from '../stores/chatReview'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const prefs = usePrefs()
const auth = useAuth()
const { account, admin, overflow } = useNav()
const review = useChatReview()
const section = computed(() => route.params.section as string)

async function logout() {
  if (await auth.logout()) await router.replace('/login')
}
</script>

<template>
  <section class="mx-auto grid max-w-md gap-5">
    <template v-if="section === 'admin'">
      <h1 class="sr-only">{{ t('nav.admin') }}</h1>
      <nav class="list" :aria-label="t('nav.admin')">
        <RouterLink v-for="n in admin" :key="n.to" :to="n.to" class="row"><component :is="n.icon" :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t(n.key) }}</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></RouterLink>
      </nav>
    </template>

    <template v-else-if="section === 'display'">
      <h1 class="sr-only">{{ t('menu.display') }}</h1>
      <div>
        <span class="label" aria-hidden="true">{{ t('menu.language') }}</span>
        <LanguageMenu id="lang-m" block />
      </div>
      <DisplayPrefs id-prefix="dp-m" />
    </template>

    <template v-else>
      <h1 class="sr-only">{{ t('nav.menu') }}</h1>
      <nav v-if="overflow.length" class="list" :aria-label="t('nav.primary')" data-testid="menu-overflow">
        <RouterLink v-for="n in overflow" :key="n.to" :to="n.to" class="row" :data-testid="`menu-${n.to.replace(/\W+/g, '-').slice(1)}`"><component :is="n.icon" :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t(n.key) }}</span><span v-if="n.to === '/moderation' && review.open" class="badge badge-accent num" :aria-label="t('moderation.openCount', review.open)">{{ review.open }}</span><ChevronRight :size="18" :class="n.to === '/moderation' && review.open ? 'flex-none text-muted' : 'row-end'" aria-hidden="true" /></RouterLink>
      </nav>
      <div>
        <p class="list-head" data-testid="signed-in-m">{{ t('menu.signedInAs', { name: auth.username }) }}</p>
        <nav class="list" :aria-label="t('nav.account')">
          <RouterLink v-for="n in account" :key="n.to" :to="n.to" class="row" :data-testid="`menu-${n.to.replace(/\W+/g, '-').slice(1)}`"><component :is="n.icon" :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t(n.key) }}</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></RouterLink>
          <RouterLink to="/password" class="row"><KeyRound :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t('menu.password') }}</span><span v-if="auth.me?.initialPassword" class="h-2.5 w-2.5 rounded-full bg-accent" aria-hidden="true" /><span v-if="auth.me?.initialPassword" class="sr-only">({{ t('password.reminder') }})</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></RouterLink>
        </nav>
      </div>
      <nav class="list" :aria-label="t('nav.menu')">
        <RouterLink v-if="admin.length" to="/menu/admin" class="row" data-testid="menu-admin"><ShieldCheck :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t('nav.admin') }}</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></RouterLink>
        <RouterLink to="/menu/display" class="row" data-testid="menu-display"><SlidersHorizontal :size="20" class="flex-none text-muted" aria-hidden="true" /><span class="row-title">{{ t('menu.displayAndLanguage') }}</span><ChevronRight :size="18" class="row-end" aria-hidden="true" /></RouterLink>
      </nav>
      <div class="list">
        <button type="button" role="switch" class="row row-2" :aria-checked="prefs.privacy" :aria-label="t('privacy.mode')" aria-describedby="privacy-hint" data-testid="menu-privacy" @click="prefs.togglePrivacy()">
          <EyeOff :size="20" class="flex-none text-muted" aria-hidden="true" />
          <span class="min-w-0 flex-1"><span class="row-title block">{{ t('privacy.mode') }}</span><span id="privacy-hint" class="row-sub block">{{ t('privacy.modeHint') }}</span></span>
          <span class="switch" aria-hidden="true" />
        </button>
      </div>
      <div class="list"><button type="button" class="row row-danger" data-testid="menu-logout" @click="logout"><LogOut :size="20" class="flex-none" aria-hidden="true" /><span class="row-title">{{ t('menu.logout') }}</span></button></div>
      <SourceLink class="mx-auto" />
    </template>
  </section>
</template>
