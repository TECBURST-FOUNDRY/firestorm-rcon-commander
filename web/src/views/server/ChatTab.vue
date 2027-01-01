<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { broadcastAction, sayAs } from '../../lib/sayAs'
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { usePageFill } from '../../lib/page'
import { ArrowDown, Send } from 'lucide-vue-next'
import { api } from '../../api'
import { errorMessage } from '../../i18n'
import { useServer } from '../../lib/serverContext'
import { useServerPerms } from '../../lib/perms'
import {
  firstIdleWarnings,
  parseLogLine,
  parseServerSay,
  parseVoteStart,
  parseWarning,
  viewKind,
} from '../../lib/logparse'
import { fmtTime, zoneHint } from '../../lib/format'
import { useStickyScroll } from '../../lib/useStickyScroll'
import { useToasts } from '../../stores/toast'
import MaskedText from '../../components/MaskedText.vue'
import HelpTip from '../../components/HelpTip.vue'
import OfflinePlayerSheet from '../../components/OfflinePlayerSheet.vue'
import { playerLink, resolveChatPlayer } from '../../lib/chatPlayers'
import { rememberOpened } from '../../lib/pickedPlayers'

const { t } = useI18n()
const fill = usePageFill()
const ctx = useServer()
const perms = useServerPerms()
const toasts = useToasts()
const router = useRouter()
const sheet = ref<InstanceType<typeof OfflinePlayerSheet>>()
const box = ref<HTMLElement>()
const say = ref('')
const KINDS = ['chat', 'player', 'vote', 'map', 'admin']
const only = ref<'all' | 'chat'>('all')

const items = computed(() =>
  firstIdleWarnings(
    ctx.lines.value
      .filter((l) => (only.value === 'chat' ? viewKind(l) === 'chat' : KINDS.includes(l.kind)))
      .map((l) => ({
        l,
        p: parseLogLine(l.text),
        warn: l.kind === 'chat' ? parseWarning(l.text) : null,
        server: l.kind === 'chat' ? parseServerSay(l.text) : null,
      }))
      .filter((x) => !(x.l.kind === 'player' && x.p && !['Enter', 'Exit'].includes(x.p.event))),
  ).slice(-400),
)
const { atBottom, onScroll, toBottom } = useStickyScroll(box, () => items.value.length)
const online = computed(() => ctx.detail.value?.playerList ?? [])

/** Online: the Players tab with that player highlighted (a link, also for phones). Gone: a small sheet. */
function open(playerId: string, name: string) {
  const p = resolveChatPlayer(online.value, { playerId, name })
  if (p) {
    rememberOpened(ctx.id.value, p)
    void router.push(playerLink(ctx.id.value, p.id))
  } else void sheet.value?.show(name, playerId)
}
const teamCls = (team: string) => (team === 'GDI' ? 'text-gdi' : team === 'Nod' ? 'text-nod' : 'text-muted')
const isJoin = (p: NonNullable<ReturnType<typeof parseLogLine>>) => p.event === 'Enter'
const isLeave = (p: NonNullable<ReturnType<typeof parseLogLine>>) => p.event === 'Exit'
async function send() {
  const text = say.value.trim()
  if (!text) return
  try {
    await api.action(ctx.id.value, { action: broadcastAction(sayAs.value), text })
    say.value = ''
    toasts.ok(t('chat.sent'))
  } catch (e) {
    toasts.error(errorMessage(e))
  }
}
</script>

<template>
  <div :class="fill ? 'flex min-h-0 flex-auto flex-col' : ''">
    <div class="mb-2 flex items-center gap-2">
      <div class="seg max-lg:flex-1" role="group" :aria-label="t('chat.show')">
        <button type="button" :aria-pressed="only === 'all'" @click="only = 'all'">
          {{ t('chat.chatAndEvents') }}
        </button>
        <button type="button" :aria-pressed="only === 'chat'" @click="only = 'chat'">{{ t('chat.chatOnly') }}</button>
      </div>
      <span
        v-if="zoneHint()"
        class="badge ms-auto self-center"
        :title="t('menu.zoneShown', { zone: zoneHint() })"
        data-testid="zone-hint"
        >{{ zoneHint() }}</span
      >
    </div>
    <div class="relative" :class="fill ? 'flex min-h-0 flex-auto flex-col' : ''">
      <div
        ref="box"
        class="card overflow-y-auto overscroll-contain py-2"
        :class="fill ? 'min-h-0 flex-auto' : 'h-[52dvh] min-h-56'"
        role="log"
        :aria-label="t('tabs.chat')"
        tabindex="0"
        @scroll.passive="onScroll"
      >
        <p v-if="!items.length" class="m-0 p-6 text-center text-muted">{{ t('chat.empty') }}</p>
        <div
          v-for="x in items"
          :key="x.l.seq"
          class="flex gap-2.5 px-3 py-1 [content-visibility:auto] [contain-intrinsic-size:auto_28px]"
        >
          <time class="num flex-none pt-0.5 text-muted" :datetime="x.l.ts">{{ fmtTime(x.l.ts) }}</time>
          <div class="min-w-0 flex-1 break-words">
            <template v-if="x.server"
              ><span class="badge badge-accent me-1.5">{{ x.server.admin ? t('chat.asAdmin') : t('chat.asHost') }}</span
              ><MaskedText :text="x.server.message"
            /></template>
            <template v-else-if="x.warn && x.p">
              <span class="badge me-1.5">{{ x.warn.idle ? t('chat.idleWarning') : t('chat.asAdmin') }}</span>
              <button
                type="button"
                class="-my-1 inline-flex min-h-9 items-center bg-transparent px-0 font-semibold hover:underline"
                :class="teamCls(x.p.team)"
                data-testid="chat-name"
                @click="open(x.p.playerId, x.p.name)"
                dir="auto"
              >
                {{ bidiSafe(x.p.name) }}
              </button>
              <span v-if="!x.warn.idle" class="ms-1 text-muted"
                ><MaskedText :text="t('chat.warned', { text: x.warn.message })"
              /></span>
            </template>
            <template v-else-if="x.l.kind === 'chat' && x.p">
              <button
                type="button"
                class="-my-1 inline-flex min-h-9 items-center bg-transparent px-0 font-bold hover:underline"
                :class="teamCls(x.p.team)"
                data-testid="chat-name"
                @click="open(x.p.playerId, x.p.name)"
                dir="auto"
              >
                {{ bidiSafe(x.p.name) }}
              </button>
              <span class="text-muted">: </span><MaskedText :text="x.p.message" />
            </template>
            <template v-else-if="x.p">
              <span v-if="x.l.kind !== 'player'" class="badge me-1.5">{{ t(`kind.${x.l.kind}`) }}</span>
              <button
                type="button"
                class="-my-1 inline-flex min-h-9 items-center bg-transparent px-0 font-semibold hover:underline"
                :class="teamCls(x.p.team)"
                data-testid="chat-name"
                @click="open(x.p.playerId, x.p.name)"
                dir="auto"
              >
                {{ bidiSafe(x.p.name) }}
              </button>
              <span v-if="isJoin(x.p)" class="ms-1 text-ok">{{ t('chat.joined') }}</span>
              <span v-else-if="isLeave(x.p)" class="ms-1 text-muted">{{ t('chat.left') }}</span>
              <span v-else class="ms-1 text-muted"><MaskedText :text="x.p.message || x.l.text" /></span>
            </template>
            <template v-else
              ><span class="badge me-1.5">{{ t(`kind.${x.l.kind}`) }}</span
              ><span class="text-muted"
                ><template v-if="x.l.kind === 'vote' && parseVoteStart(x.l.text)"
                  ><MaskedText
                    :text="
                      t('chat.voteStarted', {
                        what: parseVoteStart(x.l.text)!.what,
                        name: parseVoteStart(x.l.text)!.by,
                      })
                    " /></template
                ><MaskedText v-else :text="x.l.text" /></span
            ></template>
          </div>
        </div>
      </div>
      <button
        v-if="!atBottom"
        type="button"
        class="btn btn-primary absolute bottom-3 end-3 shadow-[var(--shadow)]"
        @click="toBottom"
      >
        <ArrowDown :size="18" aria-hidden="true" />{{ t('log.jump') }}
      </button>
    </div>
    <template v-if="perms.can('chat.send')">
      <form class="mt-2 flex items-center gap-2" @submit.prevent="send">
        <label class="sr-only" for="say-as">{{ t('chat.sendAs') }}</label>
        <select id="say-as" v-model="sayAs" class="input !w-auto flex-none">
          <option value="admin">{{ t('chat.asAdmin') }}</option>
          <option value="host">{{ t('chat.asHost') }}</option>
        </select>
        <label class="sr-only" for="say">{{ t('chat.say') }}</label>
        <input
          id="say"
          v-model="say"
          class="input min-w-0"
          maxlength="200"
          autocomplete="off"
          enterkeyhint="send"
          :placeholder="t('chat.say')"
        />
        <button
          type="submit"
          class="btn btn-primary flex-none max-lg:!px-0"
          :disabled="!say.trim()"
          :aria-label="t('players.send')"
        >
          <Send :size="18" aria-hidden="true" /><span class="max-lg:hidden">{{ t('players.send') }}</span>
        </button>
      </form>
      <div class="mt-1 flex flex-wrap items-center gap-x-1 text-muted">
        <span>{{ t('chat.sendAs') }}</span><HelpTip :label="t('chat.sendAs')" :text="t('chat.sendAsHint')" />
      </div>
    </template>
    <OfflinePlayerSheet ref="sheet" />
  </div>
</template>
