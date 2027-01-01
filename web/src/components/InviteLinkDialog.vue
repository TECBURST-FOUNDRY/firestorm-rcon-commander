<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
// The invite link, shown once: the server keeps only a hash of the token.
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, TriangleAlert } from 'lucide-vue-next'
import Dialog from './Dialog.vue'
import { fmtDateTime } from '../lib/format'
import { inviteLink } from '../lib/rbacUi'
import { isLocalHost } from '../lib/localAddress'
import { copyText } from '../lib/copyText'
import { useToasts } from '../stores/toast'

const props = defineProps<{
  modelValue: boolean
  token: string
  expiresAt: string
  username: string
  reset?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [boolean] }>()
const { t } = useI18n()
const toasts = useToasts()
const input = ref<HTMLInputElement>()
const copied = ref(false)
const location = window.location
const localOnly = isLocalHost(location.hostname)
const link = computed(() => inviteLink(location.origin, props.token))

async function copy() {
  if (!(await copyText(link.value))) {
    // not even the fallback worked: select the text so the user can copy it
    input.value?.focus()
    input.value?.select()
    toasts.info(t('invite.copyManual'))
    return
  }
  copied.value = true
  toasts.ok(t('invite.copied'))
}
</script>

<template>
  <Dialog
    :model-value="modelValue"
    :title="reset ? t('invite.resetTitle', { name: username }) : t('invite.createdTitle', { name: username })"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="flex flex-col gap-3">
      <p class="m-0">{{ reset ? t('invite.resetIntro') : t('invite.createdIntro') }}</p>
      <div>
        <label class="label" for="invite-link">{{ t('invite.link') }}</label>
        <input
          id="invite-link"
          ref="input"
          class="input mono"
          type="text"
          readonly
          :value="link"
          data-autofocus
          data-testid="invite-link"
          @focus="($event.target as HTMLInputElement).select()"
        />
      </div>
      <p v-if="localOnly" class="m-0 text-muted" data-testid="invite-address-hint">
        {{ t('invite.addressHint', { host: location.host }) }}
      </p>
      <button type="button" class="btn btn-primary self-start" data-testid="invite-copy" @click="copy">
        <Check v-if="copied" :size="18" aria-hidden="true" /><Copy v-else :size="18" aria-hidden="true" />{{
          copied ? t('invite.copied') : t('invite.copy')
        }}
      </button>
      <p class="m-0 flex items-start gap-2 text-warn">
        <TriangleAlert :size="18" class="mt-0.5 flex-none" aria-hidden="true" /><span>{{
          t('invite.onceWarning', { when: fmtDateTime(expiresAt) })
        }}</span>
      </p>
    </div>
    <template #footer>
      <button type="button" class="btn" data-testid="invite-done" @click="emit('update:modelValue', false)">
        {{ t('common.done') }}
      </button>
    </template>
  </Dialog>
</template>
