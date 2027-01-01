<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Where a binding applies: all servers, chosen servers, or servers with a tag, with a live "applies to N servers".
import { bidiSafe, searchText } from '../i18n/bidi'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AccessTargets, Scope, ScopeKind } from '../api'
import { scopeCount } from '../lib/rbacUi'

const props = defineProps<{ modelValue: Scope; targets: AccessTargets; idPrefix: string; allOnly?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [Scope] }>()
const { t } = useI18n()
const filter = ref('')

const kinds: ScopeKind[] = ['all', 'servers', 'tags']
const count = computed(() => scopeCount(props.modelValue, props.targets.servers))
const shown = computed(() => {
  const f = searchText(filter.value.trim())
  return props.targets.servers.filter((s) => !f || searchText(s.name).includes(f) || s.id.toLowerCase().includes(f))
})
function setKind(kind: ScopeKind) {
  emit(
    'update:modelValue',
    kind === 'all'
      ? { kind }
      : kind === 'servers'
        ? { kind, servers: props.modelValue.servers ?? [] }
        : { kind, tags: props.modelValue.tags ?? [] },
  )
}
function toggle(list: 'servers' | 'tags', v: string) {
  const cur = props.modelValue[list] ?? []
  emit('update:modelValue', { ...props.modelValue, [list]: cur.includes(v) ? cur.filter((x) => x !== v) : [...cur, v] })
}
</script>

<template>
  <fieldset class="m-0 flex min-w-0 flex-col gap-2 border-0 p-0" data-testid="scope-picker">
    <legend class="label">{{ t('scope.title') }}</legend>
    <div class="flex flex-col gap-1" role="radiogroup" :aria-label="t('scope.title')">
      <label v-for="k in kinds" :key="k" class="check" :class="allOnly && k !== 'all' ? 'opacity-60' : ''">
        <input
          type="radio"
          :name="`${idPrefix}-kind`"
          :value="k"
          :checked="modelValue.kind === k"
          :disabled="allOnly && k !== 'all'"
          :data-testid="`scope-${k}`"
          @change="setKind(k)"
        />
        <span>{{ t(`scope.kind_${k}`) }}</span>
      </label>
    </div>
    <p v-if="allOnly" class="hint !mt-0">{{ t('scope.superAdminAll') }}</p>

    <template v-if="modelValue.kind === 'servers'">
      <div>
        <label class="label" :for="`${idPrefix}-filter`">{{ t('scope.filterServers') }}</label>
        <input
          :id="`${idPrefix}-filter`"
          v-model="filter"
          class="input"
          type="search"
          autocomplete="off"
          spellcheck="false"
        />
      </div>
      <fieldset
        class="m-0 max-h-60 min-w-0 overflow-y-auto rounded-xl border border-border p-1"
        :aria-label="t('scope.pickServers')"
        tabindex="-1"
      >
        <label v-for="s in shown" :key="s.id" class="check !min-h-[var(--tap)] px-2">
          <input
            type="checkbox"
            :checked="modelValue.servers?.includes(s.id)"
            :data-testid="`scope-server-${s.id}`"
            @change="toggle('servers', s.id)"
          />
          <span class="min-w-0 truncate" dir="auto">{{ bidiSafe(s.name) }}</span>
        </label>
        <p v-if="!shown.length" class="m-0 p-2 text-muted">{{ t('scope.noServers') }}</p>
      </fieldset>
    </template>

    <fieldset
      v-if="modelValue.kind === 'tags'"
      class="m-0 flex min-w-0 flex-wrap gap-2 border-0 p-0"
      :aria-label="t('scope.pickTags')"
    >
      <button
        v-for="x in targets.tags"
        :key="x.tag"
        type="button"
        class="chip"
        :aria-pressed="!!modelValue.tags?.includes(x.tag)"
        :data-testid="`scope-tag-${x.tag}`"
        @click="toggle('tags', x.tag)"
      >
        {{ t('reach.tagChip', { tag: x.tag, n: x.servers }, x.servers) }}
      </button>
      <p v-if="!targets.tags.length" class="m-0 text-muted">{{ t('scope.noTags') }}</p>
    </fieldset>

    <p
      class="m-0 font-semibold"
      :class="count === 0 ? 'text-warn' : ''"
      role="status"
      aria-live="polite"
      data-testid="scope-preview"
    >
      {{ t('scope.preview', { n: count }, count) }}
    </p>
    <p v-if="modelValue.kind === 'tags'" class="hint !mt-0">{{ t('scope.tagsLive') }}</p>
  </fieldset>
</template>
