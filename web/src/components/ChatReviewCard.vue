<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// One message that wants a decision, with the messages around it. Before a decision it shows the conversation and the four
// buttons and nothing else: no score, no reason (the server sends none either, lib/chatReview.ts `revealed`). After it
// the decision, the scores and the reason, and "Change". Used on the moderation page and, with one message, in the chat tab.
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { CircleCheck, CircleHelp, Flag, Loader2, Megaphone, Swords, UserRound } from 'lucide-vue-next'
import type { ChatReviewItem, ChatVerdict } from '../api'
import MaskedText from './MaskedText.vue'
import { fmtDateTime, zoneHint } from '../lib/format'
import { currentLocale } from '../i18n'
import { VERDICTS, deliveryKey, fmtDistance, languageName, notScoredYet, pct, pctNum, revealed, teamClass, waitingKey } from '../lib/chatReview'

const props = defineProps<{
  item: ChatReviewItem
  serverName: string
  /** the verdict that is on its way (its button spins and all four wait) */
  sending?: ChatVerdict | null
  error?: string
  /** another message still wants a decision: offer the jump to it */
  hasNext?: boolean
  /** a quiet card for the dialog of the chat tab: no server line, no "show player" */
  compact?: boolean
}>()
const emit = defineEmits<{ decide: [ChatVerdict]; next: []; player: [] }>()
const { t } = useI18n()
const changing = ref(false)
const root = ref<HTMLElement>()
const icons = { abuse: Swords, spam: Megaphone, neither: CircleCheck, unsure: CircleHelp } as const
const decided = computed(() => props.item.verdict !== null)
const showButtons = computed(() => !decided.value || changing.value)
const marked = computed(() => props.item.messages.find((m) => m.target))
const locale = () => currentLocale()
const wait = computed(() => (decided.value ? '' : waitingKey(props.item)))

function pick(v: ChatVerdict) {
  if (props.sending) return
  if (decided.value && props.item.verdict === v) { changing.value = false; void focus('[data-change]'); return }
  changing.value = false
  emit('decide', v)
}
async function focus(sel: string) { await nextTick(); root.value?.querySelector<HTMLElement>(sel)?.focus() }
defineExpose({ focusFirst: () => focus('[data-verdict]'), focusChange: () => focus('[data-change]') })
async function change() { changing.value = true; await focus('[data-verdict]') }
const scoreRows = computed(() => {
  const r = props.item.result
  if (!r) return []
  return [
    { key: 'abuse', score: r.abuse }, { key: 'spam', score: r.spam },
  ].filter((x) => x.score)
})
</script>

<template>
  <article ref="root" class="card review-card" :aria-labelledby="`rv-${item.id}`" :data-testid="`review-${item.id}`" :data-decided="decided ? '1' : '0'">
    <header class="flex flex-wrap items-center gap-x-2 gap-y-1 px-3.5 pt-2.5">
      <h3 :id="`rv-${item.id}`" class="m-0 flex min-w-0 flex-1 flex-wrap items-center gap-x-2 text-[15px] font-bold">
        <span v-if="!compact" class="truncate">{{ serverName }}</span>
        <span class="tag">{{ item.channel === 'team' ? t('moderation.channelTeam') : t('moderation.channelAll') }}</span>
      </h3>
      <time class="num text-muted" :datetime="item.ts">{{ fmtDateTime(item.ts) }}<span v-if="zoneHint()"> {{ zoneHint() }}</span></time>
    </header>

    <ol class="ctx mx-3.5 mt-2" :aria-label="t('moderation.context')">
      <li v-for="(m, i) in item.messages" :key="i" class="ctx-line" :class="m.target ? 'ctx-target' : ''" :aria-current="m.target ? 'true' : undefined" :data-target="m.target ? '1' : undefined">
        <span v-if="m.target" class="inline-flex items-center gap-1 text-accent-text"><Flag :size="14" aria-hidden="true" />{{ t('moderation.marked') }}</span>
        <span v-else class="ctx-dist num" :title="t('moderation.distance')">{{ fmtDistance(m.seconds, locale()) }}</span>
        <span class="min-w-0 break-words [overflow-wrap:anywhere]"><span class="font-bold" :class="teamClass(m.team)">{{ m.name }}</span><span class="text-muted">: </span><MaskedText :text="m.text" /></span>
      </li>
    </ol>

    <div class="px-3.5 pb-3 pt-2.5">
      <!-- undecided, or changing the decision -->
      <div v-if="showButtons">
        <p v-if="wait" class="m-0 mb-2 text-[14px] text-muted" role="status" data-testid="review-wait">{{ t(wait) }}</p>
        <div class="verdicts" role="group" :aria-label="t('moderation.decideFor')" :aria-busy="!!sending">
          <button v-for="v in VERDICTS" :key="v" type="button" class="btn btn-decide !min-h-[var(--tap)] !whitespace-normal" :aria-pressed="decided ? item.verdict === v : undefined" :disabled="!!sending" data-verdict :data-testid="`verdict-${v}`" @click="pick(v)">
            <Loader2 v-if="sending === v" :size="18" class="animate-spin" aria-hidden="true" /><component :is="icons[v]" v-else :size="18" class="flex-none" aria-hidden="true" /><span class="min-w-0">{{ t(`moderation.verdict_${v}`) }}</span>
          </button>
        </div>
        <p v-if="changing" class="m-0 mt-2"><button type="button" class="btn btn-ghost" @click="changing = false; focus('[data-change]')">{{ t('common.cancel') }}</button></p>
      </div>

      <!-- decided -->
      <div v-else class="grid min-h-[96px] content-start gap-2" :data-testid="`result-${item.id}`">
        <p class="m-0 flex flex-wrap items-center gap-x-2 font-bold" role="status">
          <component :is="icons[item.verdict!]" :size="18" class="flex-none text-accent-text" aria-hidden="true" />{{ t('moderation.yourDecision', { verdict: t(`moderation.verdict_${item.verdict}`) }) }}
        </p>
        <p class="m-0 text-[14px] text-muted"><span v-if="item.verdictBy">{{ t('moderation.decidedBy', { name: item.verdictBy }) }} · </span><time v-if="item.verdictAt" :datetime="item.verdictAt">{{ fmtDateTime(item.verdictAt) }}</time><span v-if="deliveryKey(item)"> · {{ t(deliveryKey(item)) }}</span></p>
        <dl v-if="revealed(item) && item.result" class="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-0.5 text-[14px]" data-testid="review-scores">
          <template v-for="s in scoreRows" :key="s.key">
            <dt class="text-muted">{{ t(`moderation.score_${s.key}`) }}</dt>
            <dd class="m-0 num">{{ t('moderation.scoreValue', { score: pct(s.score), threshold: pctNum(s.score!.threshold) }) }}<span v-if="s.score!.flagged" class="tag tag-warn ml-2">{{ t('moderation.overThreshold') }}</span></dd>
          </template>
          <dt class="text-muted">{{ t('moderation.reason') }}</dt><dd class="m-0">{{ t(`moderation.review_${item.result.review || 'none'}`) }}</dd>
          <dt class="text-muted">{{ t('moderation.language') }}</dt><dd class="m-0">{{ languageName(item.result.language, locale()) }}</dd>
          <dt class="text-muted">{{ t('moderation.model') }}</dt><dd class="m-0 mono break-all">{{ item.result.model }}</dd>
        </dl>
        <p v-else-if="notScoredYet(item)" class="m-0 text-[14px] text-muted" data-testid="review-not-scored">{{ t('moderation.notScoredYet') }}</p>
        <p class="m-0 text-[14px] text-muted">{{ t(compact ? 'moderation.punishesNobodyShort' : 'moderation.punishesNobody') }}</p>
        <div class="flex flex-wrap gap-2">
          <button type="button" class="btn" data-change data-testid="review-change" @click="change">{{ t('moderation.change') }}</button>
          <button v-if="!compact && marked" type="button" class="btn" data-testid="review-player" @click="emit('player')"><UserRound :size="18" aria-hidden="true" />{{ t('moderation.showPlayer') }}</button>
          <button v-if="hasNext" type="button" class="btn" data-testid="review-next" @click="emit('next')">{{ t('moderation.next') }}</button>
        </div>
      </div>
      <p v-if="error" class="note-error" role="alert" data-testid="review-error">{{ error }}</p>
    </div>
  </article>
</template>
