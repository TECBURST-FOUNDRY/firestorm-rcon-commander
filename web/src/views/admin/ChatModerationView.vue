<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The settings of the optional chat moderation (docs/chat-moderation.md): what it is, what leaves the panel, the switch,
// the address and the key of the service (the key is write-only), a test, the state, the deletions that still have to
// reach the service, "send them again after a backup" and "discard all undecided".
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { CheckCircle2, CircleAlert, Loader2, Send, FlaskConical, Trash2 } from 'lucide-vue-next'
import PageHeader from '../../components/PageHeader.vue'
import { confirm } from '../../components/confirm'
import { api, ApiError, type ChatModerationSettings, type ChatTestResult } from '../../api'
import { errorMessage } from '../../i18n'
import { reauthed } from '../../lib/adminReauth'
import { browserZone, fmtDateTime, fmtNumber } from '../../lib/format'
import { localToInstant } from '../../lib/rbacUi'
import { needsKey, settingsBody, stateTone, testBody, testKey, testWorks } from '../../lib/chatReview'
import { useAuth } from '../../stores/auth'
import { useChatReview } from '../../stores/chatReview'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const auth = useAuth()
const review = useChatReview()
const toasts = useToasts()
const data = ref<ChatModerationSettings | null>(null)
const loadError = ref('')
const notBuilt = ref(false)
const form = ref({ enabled: false, url: '', key: '' })
const urlError = ref('')
const keyError = ref('')
const formError = ref('')
const saving = ref(false)
const testing = ref(false)
const result = ref<ChatTestResult | null>(null)
const resultError = ref('')

function fill(s: ChatModerationSettings) { data.value = s; form.value = { enabled: s.enabled, url: s.url, key: '' } }
async function load() {
  loadError.value = ''
  try { fill(await api.chatSettings()) } catch (e) {
    if (e instanceof ApiError && e.status === 404) notBuilt.value = true
    else loadError.value = errorMessage(e)
  }
}
onMounted(load)

const stored = computed(() => data.value ?? { url: '', keySet: false })
const keyRequired = computed(() => needsKey(form.value.url, stored.value))
const dirty = computed(() => !!data.value && (form.value.enabled !== data.value.enabled || form.value.url.trim() !== data.value.url || form.value.key !== ''))

function clearErrors() { urlError.value = ''; keyError.value = ''; formError.value = '' }
async function save(newService = false) {
  clearErrors()
  if (keyRequired.value && !form.value.key) { keyError.value = t('errors.key_needed'); return }
  saving.value = true
  let another = false
  try {
    const sent = await reauthed(() => api.saveChatSettings(settingsBody(form.value, newService)))
    if (!sent) return // the check was cancelled: the form stays as it is
    fill(sent.value)
    result.value = null
    toasts.ok(t('chatmod.saved'))
    // the menu entry depends on it (me.chatModeration)
    await Promise.allSettled([auth.load(), review.refresh()])
  } catch (e) {
    const code = e instanceof ApiError ? e.code : ''
    const field = e instanceof ApiError ? e.params.field : ''
    if (code === 'service_in_use' && !newService) another = true // asked below, once the button is free again
    else if (code === 'key_needed') keyError.value = errorMessage(e)
    else if (code === 'bad_request' && field === 'url') urlError.value = errorMessage(e)
    else if (code === 'bad_request' && field === 'key') keyError.value = errorMessage(e)
    else formError.value = errorMessage(e)
  } finally { saving.value = false }
  // the old service holds messages: what stays there is said, and the address is saved as another service on a yes
  if (another && await confirm({ title: t('chatmod.newServiceTitle'), body: t('chatmod.newServiceBody'), confirmLabel: t('chatmod.newServiceConfirm'), danger: true })) await save(true)
}
async function test() {
  clearErrors(); result.value = null; resultError.value = ''
  if (keyRequired.value && !form.value.key) { keyError.value = t('errors.key_needed'); return }
  testing.value = true
  try {
    const sent = await reauthed(() => api.testChatService(testBody(form.value, stored.value)))
    if (sent) result.value = sent.value
  } catch (e) {
    if (e instanceof ApiError && e.code === 'key_needed') keyError.value = errorMessage(e)
    else if (e instanceof ApiError && e.code === 'bad_request' && e.params.field === 'url') urlError.value = errorMessage(e)
    else resultError.value = errorMessage(e)
  } finally { testing.value = false }
}

// ---- deletions ----
const since = ref('')
const sinceAt = computed(() => localToInstant(since.value))
const resending = ref(false)
const sinceError = ref('')
const refusedError = ref('')
async function resend() {
  sinceError.value = ''
  const at = sinceAt.value
  if (!at) { sinceError.value = t('errors.field_since'); return }
  resending.value = true
  try {
    const r = await api.resendChatDeletions(at)
    toasts.ok(t('chatmod.resendDone', { n: r.count }, r.count))
    await load()
  } catch (e) { sinceError.value = errorMessage(e) } finally { resending.value = false }
}
const resendingRefused = ref(false)
async function resendRefused() {
  refusedError.value = ''
  resendingRefused.value = true
  try {
    const r = await api.resendRefusedChatDeletions()
    toasts.ok(t('chatmod.resendDone', { n: r.count }, r.count))
    await load()
  } catch (e) { refusedError.value = errorMessage(e) } finally { resendingRefused.value = false }
}
const discarding = ref(false)
async function discard() {
  if (!(await confirm({ title: t('chatmod.discardConfirmTitle'), body: t('chatmod.discardConfirmBody'), confirmLabel: t('chatmod.discardConfirm'), danger: true }))) return
  discarding.value = true
  try {
    const r = await api.discardChatChecks()
    toasts.ok(t('chatmod.discardDone', { n: r.count }, r.count))
    await Promise.allSettled([load(), auth.load(), review.refresh()])
  } catch (e) { toasts.error(errorMessage(e)) } finally { discarding.value = false }
}
const tone = computed(() => (data.value ? stateTone(data.value.state) : 'muted'))
</script>

<template>
  <section class="mx-auto flex max-w-4xl flex-col gap-3 lg:gap-4" data-testid="chatmod">
    <PageHeader flush :title="t('chatmod.title')" :intro="t('chatmod.intro')" />

    <p v-if="notBuilt" class="card m-0 p-4" role="status" data-testid="chatmod-not-built">{{ t('chatmod.notBuilt') }}</p>
    <div v-else-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert"><span class="min-w-0 flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">{{ t('common.retry') }}</button></div>
    <div v-else-if="!data" class="grid gap-3" aria-busy="true" role="status"><span class="sr-only">{{ t('common.loading') }}</span><div class="skeleton h-40" /><div class="skeleton h-56" /></div>
    <template v-else>
      <!-- what leaves, what does not -->
      <div class="card flex flex-col gap-3 p-4" data-testid="chatmod-leaves">
        <div>
          <h2 class="m-0 text-base font-bold">{{ t('chatmod.leavesTitle') }}</h2>
          <ul class="m-0 mt-1 list-disc pl-5"><li>{{ t('chatmod.leaves1') }}</li><li>{{ t('chatmod.leaves2') }}</li><li>{{ t('chatmod.leaves3') }}</li></ul>
        </div>
        <div>
          <h2 class="m-0 text-base font-bold">{{ t('chatmod.staysTitle') }}</h2>
          <ul class="m-0 mt-1 list-disc pl-5"><li>{{ t('chatmod.stays1') }}</li><li>{{ t('chatmod.stays2') }}</li></ul>
        </div>
        <p class="m-0 rounded-lg bg-surface-2 px-3 py-2 font-semibold">{{ t('chatmod.ownService') }}</p>
        <p class="m-0 rounded-lg bg-surface-2 px-3 py-2 font-semibold">{{ t('chatmod.tellPlayers') }}</p>
      </div>

      <!-- state -->
      <div class="card flex flex-col gap-2 p-4" data-testid="chatmod-state">
        <h2 class="m-0 flex flex-wrap items-center gap-x-3 gap-y-1 text-base font-bold">{{ t('chatmod.stateTitle') }}
          <span class="tag" :class="{ 'tag-ok': tone === 'ok', 'tag-warn': tone === 'warn', 'tag-danger': tone === 'danger' }" data-testid="chatmod-state-badge">{{ t(`chatmod.state_${data.state}`) }}</span>
        </h2>
        <p class="m-0">{{ t(`chatmod.stateText_${data.state}`) }} <span class="text-muted">{{ t('chatmod.since', { time: fmtDateTime(data.stateSince) }) }}</span></p>
        <dl class="m-0 grid gap-2 max-sm:grid-cols-1" :class="data.skipped ? 'grid-cols-4' : 'grid-cols-3'">
          <div class="rounded-lg bg-surface-2 px-3 py-2"><dt class="text-muted">{{ t('chatmod.open') }}</dt><dd class="num m-0 text-lg font-bold">{{ fmtNumber(data.open) }}</dd></div>
          <div class="rounded-lg bg-surface-2 px-3 py-2"><dt class="text-muted">{{ t('chatmod.waiting') }}</dt><dd class="num m-0 text-lg font-bold">{{ fmtNumber(data.waiting) }}</dd></div>
          <div class="rounded-lg bg-surface-2 px-3 py-2"><dt class="text-muted">{{ t('chatmod.dropped') }}</dt><dd class="num m-0 text-lg font-bold">{{ fmtNumber(data.dropped) }}</dd></div>
          <div v-if="data.skipped" class="rounded-lg bg-surface-2 px-3 py-2"><dt class="text-muted">{{ t('chatmod.skipped') }}</dt><dd class="num m-0 text-lg font-bold">{{ fmtNumber(data.skipped) }}</dd></div>
        </dl>
      </div>

      <!-- settings -->
      <form class="card flex flex-col gap-4 p-4" novalidate autocomplete="off" data-testid="chatmod-form" @submit.prevent="save()">
        <h2 class="m-0 text-base font-bold">{{ t('chatmod.settingsTitle') }}</h2>
        <p v-if="formError" class="note-error !mt-0" role="alert" data-testid="chatmod-error">{{ formError }}</p>
        <label class="check !min-h-[var(--tap)]"><input v-model="form.enabled" type="checkbox" data-testid="chatmod-enabled" /><span class="font-semibold">{{ t('chatmod.enable') }}</span></label>
        <div class="max-w-xl">
          <label class="fld-label" for="cm-url">{{ t('chatmod.url') }}</label>
          <input id="cm-url" v-model="form.url" class="input mono" type="url" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder="https://moderation.example.org/api" :aria-invalid="!!urlError" :aria-describedby="urlError ? 'cm-url-e' : 'cm-url-h'" data-testid="chatmod-url" @input="urlError = ''" />
          <p v-if="urlError" id="cm-url-e" class="note-error" role="alert">{{ urlError }}</p>
          <p v-else id="cm-url-h" class="note">{{ t('chatmod.urlHint') }}</p>
        </div>
        <div class="max-w-xl">
          <label class="fld-label flex flex-wrap items-center gap-x-2" for="cm-key">{{ t('chatmod.key') }}<span v-if="data.keySet" class="tag tag-ok" data-testid="chatmod-key-stored"><CheckCircle2 :size="14" aria-hidden="true" />{{ t('chatmod.keyStored') }}</span></label>
          <input id="cm-key" v-model="form.key" class="input mono" type="password" autocomplete="new-password" autocapitalize="off" spellcheck="false" maxlength="512" :placeholder="data.keySet ? '••••••••' : ''" :aria-invalid="!!keyError" :aria-describedby="keyError ? 'cm-key-e' : 'cm-key-h'" :aria-required="keyRequired" data-testid="chatmod-key" @input="keyError = ''" />
          <p v-if="keyError" id="cm-key-e" class="note-error" role="alert" data-testid="chatmod-key-error">{{ keyError }}</p>
          <p v-else id="cm-key-h" class="note">{{ keyRequired ? t('chatmod.keyRequired') : data.keySet ? t('chatmod.keyKeep') : t('chatmod.keyHint') }}</p>
        </div>
        <div class="flex flex-wrap gap-2">
          <button type="submit" class="btn btn-primary" :disabled="saving || !dirty" data-testid="chatmod-save"><Loader2 v-if="saving" :size="18" class="animate-spin" aria-hidden="true" />{{ t('chatmod.save') }}</button>
          <button type="button" class="btn" :disabled="testing" data-testid="chatmod-test" @click="test"><Loader2 v-if="testing" :size="18" class="animate-spin" aria-hidden="true" /><FlaskConical v-else :size="18" aria-hidden="true" />{{ t('chatmod.test') }}</button>
        </div>
        <div aria-live="polite">
          <p v-if="result" class="m-0 flex items-start gap-2" :class="testWorks(result) ? 'text-ok' : 'text-danger-text'" data-testid="chatmod-test-result">
            <CheckCircle2 v-if="testWorks(result)" :size="20" class="mt-0.5 flex-none" aria-hidden="true" /><CircleAlert v-else :size="20" class="mt-0.5 flex-none" aria-hidden="true" />
            <span><span class="sr-only">{{ testWorks(result) ? t('chatmod.testOkLabel') : t('chatmod.testFailLabel') }}: </span>{{ t(testKey(result)) }}</span>
          </p>
          <p v-if="resultError" class="note-error !mt-0" role="alert">{{ resultError }}</p>
        </div>
      </form>

      <!-- deletions -->
      <div class="card flex flex-col gap-3 p-4" data-testid="chatmod-deletions">
        <h2 class="m-0 text-base font-bold">{{ t('chatmod.deletionsTitle') }}</h2>
        <p class="m-0" data-testid="chatmod-pending">{{ data.deletions.pending ? t('chatmod.deletionsPending', { n: fmtNumber(data.deletions.pending) }, data.deletions.pending) : t('chatmod.deletionsNone') }}</p>
        <div v-if="data.deletions.refused.length">
          <p class="m-0 font-semibold text-warn">{{ t('chatmod.deletionsRefused') }}</p>
          <ul class="m-0 mt-1 list-disc pl-5" data-testid="chatmod-refused"><li v-for="(r, i) in data.deletions.refused" :key="i" class="num">{{ t('chatmod.refusedRow', { time: fmtDateTime(r.at), status: r.status, code: r.code }) }}</li></ul>
          <button type="button" class="btn mt-2" :disabled="resendingRefused" data-testid="chatmod-resend-refused" @click="resendRefused"><Loader2 v-if="resendingRefused" :size="18" class="animate-spin" aria-hidden="true" /><Send v-else :size="18" aria-hidden="true" />{{ t('chatmod.resendButton') }}</button>
          <p v-if="refusedError" class="note-error" role="alert">{{ refusedError }}</p>
        </div>
        <div class="max-w-xl border-t border-border pt-3">
          <h3 class="m-0 text-base font-bold">{{ t('chatmod.resendTitle') }}</h3>
          <p class="note">{{ t('chatmod.resendHint') }}</p>
          <label class="fld-label mt-2" for="cm-since">{{ t('chatmod.resendLabel') }}</label>
          <div class="flex flex-wrap items-center gap-2">
            <input id="cm-since" v-model="since" type="datetime-local" class="input !w-auto" :aria-invalid="!!sinceError" aria-describedby="cm-since-h" data-testid="chatmod-since" @input="sinceError = ''" />
            <button type="button" class="btn" :disabled="resending || !since" data-testid="chatmod-resend" @click="resend"><Loader2 v-if="resending" :size="18" class="animate-spin" aria-hidden="true" /><Send v-else :size="18" aria-hidden="true" />{{ t('chatmod.resendButton') }}</button>
          </div>
          <p v-if="sinceError" class="note-error" role="alert">{{ sinceError }}</p>
          <p id="cm-since-h" class="note" data-testid="chatmod-zone">{{ t('chatmod.resendZone', { zone: browserZone() }) }}<template v-if="sinceAt"> {{ t('chatmod.resendWill', { time: fmtDateTime(sinceAt) }) }}</template></p>
        </div>
      </div>

      <!-- discard -->
      <div class="card flex flex-col gap-2 p-4">
        <h2 class="m-0 text-base font-bold">{{ t('chatmod.discardTitle') }}</h2>
        <p class="m-0 max-w-prose text-muted">{{ t('chatmod.discardHint') }}</p>
        <button type="button" class="btn btn-outline-danger self-start" :disabled="discarding" data-testid="chatmod-discard" @click="discard"><Loader2 v-if="discarding" :size="18" class="animate-spin" aria-hidden="true" /><Trash2 v-else :size="18" aria-hidden="true" />{{ t('chatmod.discardButton') }}</button>
      </div>
    </template>
  </section>
</template>
