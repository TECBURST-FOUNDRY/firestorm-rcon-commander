<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// "Report" on a line of the chat tab: the message and the four buttons of the moderation page, in a dialog. A message that
// the chat moderation did not take in answers check_not_found, which is said in plain words.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Dialog from './Dialog.vue'
import ChatReviewCard from './ChatReviewCard.vue'
import VerdictHelp from './VerdictHelp.vue'
import { api, ApiError, type ChatReviewItem, type ChatVerdict } from '../api'
import { errorMessage } from '../i18n'
import { useChatReview } from '../stores/chatReview'

const { t } = useI18n()
const review = useChatReview()
const item = ref<ChatReviewItem | null>(null)
const sending = ref<ChatVerdict | null>(null)
const error = ref('')
const open = computed({ get: () => item.value !== null, set: (v) => { if (!v) item.value = null } })

/** `message`: what the chat tab knows about the line (the marked message; the service's context comes back with the decision). */
function show(serverId: string, chatId: string, message: { name: string; team: string; text: string }, ts: string) {
  error.value = ''; sending.value = null
  item.value = { id: chatId, serverId, ts, channel: 'all', messages: [{ ...message, seconds: 0, target: true }], state: 'ready', verdict: null, verdictBy: null, verdictAt: null, verdictState: null, result: null }
}
async function decide(v: ChatVerdict) {
  const it = item.value
  if (!it) return
  sending.value = v; error.value = ''
  try {
    const next = await api.chatVerdict(it.serverId, it.id, v)
    // keep the line the person saw when the service has no context for it
    item.value = { ...next, messages: next.messages.length ? next.messages : it.messages }
    void review.refresh()
  } catch (e) { error.value = e instanceof ApiError && e.code === 'check_not_found' ? t('moderation.notTakenIn') : errorMessage(e) } finally { sending.value = null }
}
defineExpose({ show })
</script>

<template>
  <Dialog v-model="open" :title="t('moderation.reportTitle')" :description="t('moderation.reportIntro')" wide>
    <VerdictHelp v-if="item && item.verdict === null" />
    <ChatReviewCard v-if="item" :item="item" server-name="" compact :sending="sending" :error="error" @decide="decide" />
    <template #footer><button type="button" class="btn" data-testid="report-close" @click="open = false">{{ t('moderation.reportClose') }}</button></template>
  </Dialog>
</template>
