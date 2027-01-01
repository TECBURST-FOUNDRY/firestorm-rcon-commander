<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Dialog from '../../components/Dialog.vue'
import { usePageFill } from '../../lib/page'
import { useWide } from '../../lib/useMedia'
import { CornerDownLeft, List, ShieldAlert, Trash2 } from 'lucide-vue-next'
import { api, type CommandHelp } from '../../api'
import { errorMessage } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import MaskedText from '../../components/MaskedText.vue'
import { consoleHistoryKey } from '../../lib/sessionData'
import CommandList from '../../components/CommandList.vue'
import { confirm } from '../../components/confirm'
import { commandLine, commandOf, isGameBan, isRisky } from '../../lib/commands'

const { t } = useI18n()
const wide = useWide()
const fill = usePageFill()
const ctx = useServer()
const HKEY = consoleHistoryKey(ctx.id.value)
const input = ref('')
const commands = ref<CommandHelp[] | null>(null)
const commandsFailed = ref(false)
const panelOpen = ref(false)
const entries = ref<{ cmd: string; out: string; err: boolean }[]>([])
const history = ref<string[]>(
  (() => {
    try {
      return JSON.parse(sessionStorage.getItem(HKEY) ?? '[]')
    } catch {
      return []
    }
  })(),
)
const hIdx = ref(-1)
const busy = ref(false)
const out = ref<HTMLElement>()

async function loadCommands() {
  commandsFailed.value = false
  try {
    commands.value = (await api.commandsHelp(ctx.id.value)).commands
  } catch {
    // no descriptions (older panel or a slow game): the plain list still gives names and completion
    try {
      commands.value = (await api.commands(ctx.id.value)).commands.map((name) => ({ name, help: '', syntax: '' }))
    } catch {
      commandsFailed.value = true
    }
  }
}
onMounted(loadCommands)

const word = computed(() => input.value.trimStart().split(/\s+/)[0] ?? '')
const hasArgs = computed(() => /\s/.test(input.value.trimStart()))
const suggestions = computed(() => {
  if (!word.value || hasArgs.value) return []
  const w = word.value.toLowerCase()
  return (commands.value ?? [])
    .map((c) => c.name)
    .filter((c) => c.toLowerCase().startsWith(w) && c.toLowerCase() !== w)
    .slice(0, 8)
})
// the description and syntax of the command being typed
const current = computed(() => commandOf(commands.value ?? [], word.value))

async function run(cmd = input.value) {
  cmd = cmd.trim()
  if (!cmd || busy.value) return
  if (
    isRisky(cmd) &&
    !(await confirm({
      title: t('console.riskyTitle', { cmd: cmd.split(/\s+/)[0] }),
      body: t(isGameBan(cmd) ? 'console.gameBanBody' : 'console.riskyBody'),
      confirmLabel: t('console.run'),
      danger: true,
    }))
  )
    return
  busy.value = true
  let res = { cmd, out: '', err: false }
  try {
    res.out = (await api.console(ctx.id.value, cmd)).output
  } catch (e) {
    res = {
      cmd,
      out:
        errorMessage(e) +
        ((e as { params?: { message?: string } }).params?.message
          ? `\n${(e as { params: { message: string } }).params.message}`
          : ''),
      err: true,
    }
  }
  entries.value.push(res)
  history.value = [cmd, ...history.value.filter((h) => h !== cmd)].slice(0, 50)
  try {
    sessionStorage.setItem(HKEY, JSON.stringify(history.value))
  } catch {
    /* ignore */
  }
  input.value = ''
  hIdx.value = -1
  busy.value = false
  await nextTick()
  if (out.value) out.value.scrollTop = out.value.scrollHeight
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'ArrowUp' && history.value.length) {
    e.preventDefault()
    hIdx.value = Math.min(hIdx.value + 1, history.value.length - 1)
    input.value = history.value[hIdx.value]!
  } else if (e.key === 'ArrowDown') {
    e.preventDefault()
    hIdx.value = Math.max(hIdx.value - 1, -1)
    input.value = hIdx.value < 0 ? '' : history.value[hIdx.value]!
  } else if (e.key === 'Tab' && suggestions.value.length && !e.shiftKey) {
    e.preventDefault()
    input.value = suggestions.value[0] + ' '
  }
}
const pick = (c: string) => {
  input.value = commandLine(c)
  panelOpen.value = false
  void nextTick(() => document.getElementById('console-in')?.focus())
}
</script>

<template>
  <div :class="fill ? 'flex min-h-0 flex-auto flex-col' : 'grid gap-3 lg:grid-cols-[19rem_1fr] lg:items-start'">
    <!-- Desktop: command list as a side column -->
    <aside v-if="wide" class="card flex h-[calc(54dvh+9rem)] flex-col gap-2 p-3" :aria-label="t('commands.title')">
      <h2 class="m-0 text-base font-bold">{{ t('commands.title') }}</h2>
      <CommandList
        id-prefix="cmd-side"
        :commands="commands"
        :error="commandsFailed"
        @pick="pick($event.name)"
        @retry="loadCommands"
      />
    </aside>

    <div class="flex min-w-0 flex-col gap-2 lg:gap-3" :class="fill ? 'min-h-0 flex-auto' : ''">
      <div
        ref="out"
        class="logbox card overflow-y-auto overscroll-contain p-3"
        :class="fill ? 'min-h-0 flex-auto' : 'h-[44dvh] lg:h-[54dvh]'"
        role="log"
        :aria-label="t('tabs.console')"
        tabindex="0"
      >
        <p v-if="!entries.length" class="m-0 text-start font-sans text-muted" dir="auto">{{ t('console.empty') }}</p>
        <div v-for="(e, i) in entries" :key="i" class="mb-3" data-keep>
          <div class="font-bold text-accent-text">&gt; <MaskedText dir="ltr" :text="e.cmd" /></div>
          <pre
            class="m-0 whitespace-pre-wrap break-words font-[inherit]"
            :class="e.err ? 'text-danger-text' : ''"
          ><MaskedText :dir="e.err || !e.out ? undefined : 'ltr'" :text="e.out || t('console.noOutput')" /></pre>
        </div>
      </div>

      <div
        v-if="current && (current.help || current.syntax)"
        class="m-0 flex flex-col gap-0.5 rounded-xl bg-surface-2 px-3 py-2"
        aria-live="polite"
        data-testid="command-hint"
      >
        <span v-if="current.help" class="text-muted" dir="auto">{{ bidiSafe(current.help) }}</span>
        <span v-if="current.syntax" class="mono break-words rtl:![direction:rtl]"
          ><span class="font-sans text-muted">{{ t('commands.syntax') }}</span
          >{{ ' ' }}<bdi dir="ltr">{{ current.syntax }}</bdi></span
        >
      </div>
      <p v-if="isRisky(input)" class="m-0 flex items-center gap-2 text-warn" role="status">
        <ShieldAlert :size="18" aria-hidden="true" />{{ t('console.riskyHint') }}
      </p>
      <div v-if="suggestions.length" class="scroll-x flex gap-2" role="group" :aria-label="t('console.suggestions')">
        <button v-for="c in suggestions" :key="c" type="button" class="chip mono" @mousedown.prevent @click="pick(c)">
          {{ c }}
        </button>
      </div>
      <form class="flex items-center gap-2" @submit.prevent="run()">
        <button
          v-if="!wide"
          type="button"
          class="btn btn-icon flex-none"
          aria-haspopup="dialog"
          :aria-label="t('commands.title')"
          :title="t('commands.title')"
          data-testid="commands-toggle"
          @click="panelOpen = true"
        >
          <List :size="18" aria-hidden="true" />
        </button>
        <label class="sr-only" for="console-in">{{ t('console.input') }}</label>
        <input
          id="console-in"
          v-model="input"
          class="input mono"
          autocomplete="off"
          autocapitalize="off"
          autocorrect="off"
          spellcheck="false"
          enterkeyhint="send"
          :placeholder="t('console.placeholder')"
          @keydown="onKey"
        />
        <button type="submit" class="btn btn-primary flex-none" :disabled="busy || !input.trim()">
          <CornerDownLeft :size="18" aria-hidden="true" /><span class="sr-only sm:not-sr-only">{{
            t('console.run')
          }}</span>
        </button>
      </form>
      <!-- the hint is about arrow keys, which a phone does not have -->
      <div v-if="wide" class="flex items-center gap-2 text-muted">
        <span class="flex-1">{{ t('console.historyHint') }}</span>
        <button v-if="entries.length" type="button" class="btn btn-ghost btn-sm" @click="entries = []">
          <Trash2 :size="16" aria-hidden="true" />{{ t('common.clear') }}
        </button>
      </div>
      <div v-if="history.length" class="flex items-center gap-2">
        <div class="scroll-x flex min-w-0 flex-1 gap-2" role="group" :aria-label="t('console.history')">
          <button v-for="h in history.slice(0, 8)" :key="h" type="button" class="chip mono" @click="run(h)">
            <MaskedText :text="h" />
          </button>
        </div>
        <button
          v-if="!wide && entries.length"
          type="button"
          class="btn btn-ghost btn-icon flex-none"
          :aria-label="t('common.clear')"
          @click="entries = []"
        >
          <Trash2 :size="18" aria-hidden="true" />
        </button>
      </div>
    </div>

    <Dialog v-if="!wide" v-model="panelOpen" :title="t('commands.title')">
      <CommandList
        id-prefix="cmd-sheet"
        describe
        :commands="commands"
        :error="commandsFailed"
        @pick="pick($event.name)"
        @retry="loadCommands"
      />
    </Dialog>
  </div>
</template>
