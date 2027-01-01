<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The frame of the pages that need no session (login, first-run setup, invite): logo, language, the card, the source link.
import BrandLogo from './BrandLogo.vue'
import SourceLink from './SourceLink.vue'
import LanguageMenu from './LanguageMenu.vue'

defineProps<{ title: string; subtitle?: string }>()
</script>

<template>
  <main class="relative grid min-h-dvh place-items-center overflow-hidden px-4 py-10">
    <div
      class="pointer-events-none absolute inset-0 -z-10 opacity-70"
      style="
        background: radial-gradient(
          60rem 30rem at 50% -10%,
          color-mix(in srgb, var(--accent) 22%, transparent),
          transparent 70%
        );
      "
      aria-hidden="true"
    />
    <div class="absolute end-3 top-3">
      <LanguageMenu id="lang-a" align="end" />
    </div>
    <div class="flex w-full max-w-md flex-col items-center gap-6">
      <div class="w-full text-center">
        <BrandLogo class="mx-auto h-auto w-full max-w-[min(26rem,100%)]" aria-hidden="true" />
      </div>
      <div class="card w-full max-w-sm p-6 shadow-[var(--shadow)]">
        <h1 class="m-0 text-xl font-extrabold">{{ title }}</h1>
        <p v-if="subtitle" class="mb-4 mt-1 text-muted">{{ subtitle }}</p>
        <slot />
      </div>
      <SourceLink />
    </div>
  </main>
</template>
