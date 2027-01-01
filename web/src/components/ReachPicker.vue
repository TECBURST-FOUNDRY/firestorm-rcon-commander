<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<!-- Copyright (C) 2026 TECBURST and contributors -->
<script setup lang="ts">
// Where a ban applies: this server, servers with a tag, or all our servers. Offers only what the
// account may use; "all" never reads "this server only", even with one server (it covers later ones).
import { useI18n } from 'vue-i18n'
import { useBanReach, type ReachChoice } from '../lib/banReach'

const props = defineProps<{ options: ReachChoice; scopeCount: number }>()
const { t } = useI18n()
const br = useBanReach()
const toggleTag = (tag: string) => {
  props.options.tags = props.options.tags.includes(tag)
    ? props.options.tags.filter((x) => x !== tag)
    : [...props.options.tags, tag]
}
</script>

<template>
  <fieldset v-if="br.reaches.value.length > 1" class="m-0 flex flex-col gap-2 border-0 p-0" data-testid="reach-picker">
    <legend class="label">{{ t('reach.title') }}</legend>
    <div class="flex flex-wrap gap-2" role="radiogroup" :aria-label="t('reach.title')">
      <button
        v-for="r in br.reaches.value"
        :key="r"
        type="button"
        role="radio"
        class="chip"
        :aria-checked="options.reach === r"
        :aria-pressed="options.reach === r"
        :data-testid="`reach-${r}`"
        @click="options.reach = r"
      >
        {{ r === 'tags' && !br.canAll.value ? t('reach.mine') : t(`reach.${r}`) }}
      </button>
    </div>
    <div v-if="options.reach === 'tags'" class="flex flex-wrap gap-2" role="group" :aria-label="t('reach.pickTags')">
      <button
        v-for="x in br.offeredTags.value"
        :key="x.tag"
        type="button"
        class="chip"
        :aria-pressed="options.tags.includes(x.tag)"
        :data-testid="`reach-tag-${x.tag}`"
        @click="toggleTag(x.tag)"
      >
        {{ t('reach.tagChip', { tag: x.tag, n: x.servers }, x.servers) }}
      </button>
    </div>
    <p v-if="options.reach === 'tags' && !options.tags.length" class="field-error m-0" role="alert">
      {{ t('reach.needTag') }}
    </p>
    <p class="hint !mt-0" aria-live="polite" data-testid="reach-hint">
      {{ t(br.hint(options).key, { n: scopeCount }, scopeCount) }}
    </p>
    <p
      v-if="options.reach === 'all' && scopeCount > 1"
      class="field-error !mt-0"
      role="status"
      data-testid="reach-warn"
    >
      {{ t('reach.allWarn', { n: scopeCount }) }}
    </p>
    <slot />
  </fieldset>
  <template v-else>
    <slot />
    <p class="hint !mt-0" aria-live="polite">{{ t('players.banScopeOne') }}</p>
  </template>
</template>
