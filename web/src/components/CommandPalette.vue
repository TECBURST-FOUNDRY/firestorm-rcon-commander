<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// Ctrl/Cmd+K: every page, server and action by name, with its shortcut beside it; "?" shows the shortcuts alone. The list
// is what lib/shortcuts.ts knows at the moment, so a shortcut can not be missing here.
import { bidiSafe } from '../i18n/bidi'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Search } from 'lucide-vue-next'
import { caps, commands, findCommands, isMac, type Command, type Group } from '../lib/shortcuts'
import { dialogOpened } from '../lib/openDialogs'

const { t } = useI18n()
const el = ref<HTMLDialogElement>()
const input = ref<HTMLInputElement>()
const open = ref(false)
const keysOnly = ref(false)
const q = ref('')
const active = ref(0)
let gone = () => {}

const GROUPS: Group[] = ['nav', 'actions', 'server']
const found = computed(() =>
  findCommands(commands.value, q.value).filter((c) => c.id !== 'palette' && (!keysOnly.value || c.keys)),
)
const groups = computed(() => {
  let n = 0
  return GROUPS.map((g) => ({
    g,
    items: found.value.filter((c) => c.run && c.group === g).map((c) => ({ c, i: n++ })),
  })).filter((x) => x.items.length)
})
const flat = computed(() => groups.value.flatMap((g) => g.items.map((x) => x.c)))
const listed = computed(() => [
  ...commands.value.filter((c) => c.id === 'palette' && !q.value),
  ...found.value.filter((c) => !c.run),
])
const keysOf = (c: Command) => caps(c.keys!, isMac, (k) => t(`keys.${k}`))

async function show(keys = false) {
  keysOnly.value = keys
  q.value = ''
  active.value = 0
  open.value = true
  await nextTick()
  if (!el.value || el.value.open) return
  el.value.showModal()
  gone = dialogOpened(hide, el.value)
  input.value?.focus()
}
function hide() {
  el.value?.close()
}
function onClose() {
  gone()
  open.value = false
}
onBeforeUnmount(() => gone())
watch(q, () => {
  active.value = 0
})
watch(active, async (i) => {
  await nextTick()
  document.getElementById(`cmd-${i}`)?.scrollIntoView({ block: 'nearest' })
})

/** Close first: the focus goes back to where it was, then the command may move it. */
function run(c?: Command) {
  if (!c) return
  hide()
  setTimeout(() => c.run!())
}
function onKey(e: KeyboardEvent) {
  if (e.isComposing) return
  const n = flat.value.length
  if (e.key === 'Enter') {
    e.preventDefault()
    run(flat.value[active.value])
  } else if (!n) return
  else if (e.key === 'ArrowDown') {
    e.preventDefault()
    active.value = (active.value + 1) % n
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    active.value = (active.value + n - 1) % n
  }
}
defineExpose({ show })
</script>

<template>
  <dialog
    ref="el"
    class="dlg !mb-auto !mt-[12vh] !max-h-[70dvh]"
    :aria-label="keysOnly ? t('palette.keys') : t('palette.title')"
    data-testid="palette"
    @close="onClose"
    @click="$event.target === el && hide()"
  >
    <template v-if="open">
      <div class="flex h-[48px] flex-none items-center gap-2 border-b border-border px-4">
        <Search :size="18" class="flex-none text-muted" aria-hidden="true" />
        <input
          ref="input"
          v-model="q"
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="palette-list"
          aria-autocomplete="list"
          autocomplete="off"
          spellcheck="false"
          :aria-activedescendant="flat.length ? `cmd-${active}` : undefined"
          class="h-[32px] min-w-0 flex-1 rounded-md border-0 bg-transparent px-1 text-[16px]"
          :placeholder="keysOnly ? t('palette.keys') : t('palette.hint')"
          :aria-label="keysOnly ? t('palette.keys') : t('palette.hint')"
          @keydown="onKey"
        />
      </div>
      <div class="min-h-0 flex-auto overflow-y-auto p-2 text-[14px]">
        <div id="palette-list" role="listbox" :aria-label="t('palette.title')">
          <div v-for="g in groups" :key="g.g" role="group" :aria-label="t(`palette.group_${g.g}`)">
            <p class="m-0 px-2 pb-1 pt-2 font-semibold text-muted" aria-hidden="true">
              {{ t(`palette.group_${g.g}`) }}
            </p>
            <div
              v-for="{ c, i } in g.items"
              :id="`cmd-${i}`"
              :key="c.id"
              role="option"
              :aria-selected="i === active"
              class="flex min-h-[32px] cursor-pointer items-center gap-[10px] rounded-md px-2"
              :class="i === active ? 'bg-surface-3' : ''"
              @pointermove="active = i"
              @click="run(c)"
            >
              <component :is="c.icon" v-if="c.icon" :size="18" class="flex-none text-muted" aria-hidden="true" /><span
                class="min-w-0 flex-1 truncate"
                dir="auto"
                >{{ bidiSafe(c.label) }}</span
              >
              <span v-if="c.keys" class="flex flex-none gap-1" dir="ltr"
                ><kbd v-for="k in keysOf(c)" :key="k" class="kbd">{{ k }}</kbd></span
              >
            </div>
          </div>
        </div>
        <p v-if="!flat.length && !listed.length" class="m-0 px-2 py-3 text-muted" role="status">
          {{ t('palette.none') }}
        </p>
        <template v-if="listed.length">
          <h2 class="px-2 pb-1 pt-3 text-[14px] font-semibold text-muted">{{ t('palette.keys') }}</h2>
          <dl class="m-0">
            <div v-for="c in listed" :key="c.id" class="flex min-h-[30px] items-center gap-3 px-2">
              <dt class="min-w-0 flex-1">{{ bidiSafe(c.label) }}</dt>
              <dd class="m-0 flex flex-none gap-1" dir="ltr">
                <kbd v-for="k in keysOf(c)" :key="k" class="kbd">{{ k }}</kbd>
              </dd>
            </div>
          </dl>
        </template>
      </div>
    </template>
  </dialog>
</template>
