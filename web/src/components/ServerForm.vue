<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../i18n/bidi'
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, ApiError, type ServerConfig, type ServerInput, type ServerSummary } from '../api'
import { errorMessage } from '../i18n'
import { errorField, passwordRequired } from '../lib/rules'
import { formLocks, readTags, serverChanges, showTags, takeBaseline } from '../lib/serverForm'
import { maskText } from '../lib/masker'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { usePrefs } from '../stores/prefs'
import { ChevronDown } from 'lucide-vue-next'
import ManagedBadge from './ManagedBadge.vue'

const props = defineProps<{
  mode: 'add' | 'edit'
  serverId?: string
  initial?: ServerConfig
  serverName?: string
  tagsManaged?: boolean
}>()
const emit = defineEmits<{ saved: [ServerSummary, number] }>()
const { t } = useI18n()
const auth = useAuth()
const fleet = useFleet()
const prefs = usePrefs()
// The form compares with the server's values of the moment it opened, not with the live ones: when somebody else saves
// meanwhile, the live values differ from what this form shows, and saving would put the old ones back.
const base = ref(takeBaseline(props.initial))
// What the account may not change is shown but disabled; the server refuses it anyway (docs/api.md, PATCH).
const edit = props.mode === 'edit'
const lock = computed(() =>
  formLocks(
    edit,
    {
      connection: auth.canGlobal('servers.connection'),
      updateCommand: auth.canGlobal('servers.update_command'),
      tags: auth.canGlobal('servers.tags'),
      settings: auth.can('server.settings', props.serverId ?? ''),
      // auto update runs the update command: it needs server.update (on the server; for a new one on every server, like the backend)
      updateHere: auth.can('server.update', props.serverId ?? ''),
      updateEverywhere: auth.canEverywhere('server.update'),
    },
    props.tagsManaged,
  ),
)
const anyLock = computed(() => Object.values(lock.value).some(Boolean))

const f = reactive({
  name: base.value?.name ?? '',
  // the very first server is most likely on this same PC
  host: base.value?.host ?? (props.mode === 'add' && fleet.loaded && !fleet.totals.servers ? '127.0.0.1' : ''),
  rconPort: String(base.value?.rconPort ?? 7777),
  password: '',
  gamePort: base.value?.gamePort ? String(base.value.gamePort) : '',
  runtime: base.value?.runtime ?? 'none',
  unit: base.value?.unit ?? '',
  userUnit: base.value?.userUnit ?? false,
  updateCommand: base.value?.updateCommand ?? '',
  autoUpdateWhenEmpty: base.value?.autoUpdateWhenEmpty ?? false,
  tags: showTags(base.value?.tags ?? []),
})
const tagList = computed(() => readTags(f.tags, base.value?.tags))
// privacy mode: the address of the game server is masked until the field is focused
const hostFocus = ref(false)
const hostShown = computed(() => (prefs.privacy && !hostFocus.value ? maskText(f.host) : f.host))
const errors = ref<{ id: string; msg: string }[]>([])
const busy = ref(false)
const summary = ref<HTMLElement>()
const advancedOpen = ref(base.value?.runtime === 'systemd')
const err = (id: string) => errors.value.find((e) => e.id === id)?.msg
const passwordSet = computed(() => props.mode === 'edit' && !!base.value?.passwordSet)
// a new host or port never gets the stored password: ask for it again
const pwRequired = computed(() => props.mode === 'add' || passwordRequired(base.value, f.host, f.rconPort))
const port = (s: string) => (/^\d{1,5}$/.test(s) && +s >= 1 && +s <= 65535 ? +s : null)

function validate() {
  const e: { id: string; msg: string }[] = []
  if (!f.name.trim()) e.push({ id: 'sf-name', msg: t('serverForm.errName') })
  if (!f.host.trim() || /\s/.test(f.host.trim())) e.push({ id: 'sf-host', msg: t('serverForm.errHost') })
  if (port(f.rconPort) === null) e.push({ id: 'sf-rcon', msg: t('serverForm.errPort') })
  if (f.gamePort && port(f.gamePort) === null) {
    advancedOpen.value = true
    e.push({ id: 'sf-game', msg: t('serverForm.errPort') })
  }
  if (pwRequired.value && !f.password)
    e.push({
      id: 'sf-password',
      msg: t(props.mode === 'add' ? 'serverForm.errPassword' : 'serverForm.errPasswordChanged'),
    })
  const hasCmd = !!f.updateCommand.trim() || (lock.value.cmd && !!base.value?.updateCommandSet)
  if (f.runtime === 'systemd' && f.autoUpdateWhenEmpty && !hasCmd) {
    advancedOpen.value = true
    e.push({ id: 'sf-update', msg: t('serverForm.errUpdateCommand') })
  }
  if (f.runtime === 'systemd' && !f.unit.trim()) {
    advancedOpen.value = true
    e.push({ id: 'sf-unit', msg: t('serverForm.errUnit') })
  }
  return e
}

async function submit() {
  errors.value = validate()
  if (errors.value.length) {
    await Promise.resolve()
    summary.value?.focus()
    return
  }
  const input: ServerInput = {
    name: f.name.trim(),
    host: f.host.trim(),
    rconPort: port(f.rconPort)!,
    gamePort: f.gamePort ? port(f.gamePort) : null,
    runtime: f.runtime,
    unit: f.runtime === 'systemd' ? f.unit.trim() : '',
    userUnit: f.runtime === 'systemd' && f.userUnit,
    updateCommand: f.runtime === 'systemd' ? f.updateCommand.trim() : '',
    autoUpdateWhenEmpty: f.runtime === 'systemd' && f.autoUpdateWhenEmpty,
    tags: tagList.value,
  }
  if (f.password) input.password = f.password
  busy.value = true
  try {
    const mark = fleet.mark()
    let s: ServerSummary
    if (props.mode === 'add') s = await api.createServer(input)
    else {
      const body = serverChanges(base.value!, input, lock.value)
      s = await api.updateServer(props.serverId!, body)
      // what was saved is the new starting point (the password is never kept)
      const { password, ...kept } = body
      base.value = { ...base.value!, ...kept, passwordSet: base.value!.passwordSet || !!password } as ServerConfig
      f.password = ''
    }
    emit('saved', s, mark)
  } catch (ex) {
    const field = errorField(ex)
    // a refusal of the account's rights belongs to no field (the name is only what a waiting_* refusal of the file is about)
    const general =
      ex instanceof ApiError && ex.status === 403 && !String(ex.params.reason ?? '').startsWith('waiting_')
    const id = field === 'password' ? 'sf-password' : field === 'updateCommand' ? 'sf-update' : general ? '' : 'sf-name'
    if (id === 'sf-update') advancedOpen.value = true
    errors.value = [{ id, msg: errorMessage(ex) }]
    await Promise.resolve()
    summary.value?.focus()
  } finally {
    busy.value = false
  }
}
defineExpose({ submit, busy })
</script>

<template>
  <form class="flex flex-col gap-4" novalidate autocomplete="off" @submit.prevent="submit">
    <div v-if="errors.length" ref="summary" tabindex="-1" role="alert" class="rounded-xl border border-danger-text p-3">
      <p class="m-0 font-bold text-danger-text">{{ t('common.fixErrors') }}</p>
      <ul class="m-0 mt-1 list-disc ps-5">
        <li v-for="e in errors" :key="e.id">
          <a v-if="e.id" :href="`#${e.id}`">{{ e.msg }}</a><template v-else>{{ e.msg }}</template>
        </li>
      </ul>
    </div>
    <p v-if="anyLock" class="m-0 text-muted" role="note" data-testid="form-locked">{{ t('serverForm.locked') }}</p>
    <div>
      <label class="label" for="sf-name">{{ t('serverForm.name') }}</label>
      <input
        id="sf-name"
        v-model="f.name"
        class="input"
        autocomplete="off"
        :disabled="lock.settings"
        :aria-invalid="!!err('sf-name')"
      />
      <p class="hint">{{ t('serverForm.nameHint') }}</p>
      <p v-if="serverName && serverName !== f.name" class="hint flex flex-wrap items-center gap-2">
        <span
          >{{ t('serverForm.listName') }} <b class="text-text" dir="auto">{{ bidiSafe(serverName) }}</b></span
        >
        <button type="button" class="btn btn-sm" @click="f.name = serverName">{{ t('serverForm.useListName') }}</button>
      </p>
    </div>
    <div class="grid gap-4 sm:grid-cols-[1fr_9rem]">
      <div>
        <label class="label" for="sf-host">{{ t('serverForm.host') }}</label>
        <input
          id="sf-host"
          :value="hostShown"
          :disabled="lock.conn"
          class="input"
          @focus="hostFocus = true"
          @blur="hostFocus = false"
          @input="f.host = ($event.target as HTMLInputElement).value"
          inputmode="url"
          autocapitalize="off"
          autocomplete="off"
          spellcheck="false"
          placeholder="eu1.example.com"
          :aria-invalid="!!err('sf-host')"
        />
      </div>
      <div>
        <label class="label" for="sf-rcon">{{ t('serverForm.rconPort') }}</label>
        <input
          id="sf-rcon"
          v-model="f.rconPort"
          :disabled="lock.conn"
          class="input num"
          inputmode="numeric"
          autocomplete="off"
          :aria-invalid="!!err('sf-rcon')"
        />
      </div>
    </div>
    <div>
      <label class="label" for="sf-password"
        >{{ t('serverForm.password')
        }}<span v-if="passwordSet" class="badge badge-ok ms-2 align-middle">{{
          t('serverForm.passwordIsSet')
        }}</span></label
      >
      <input
        id="sf-password"
        v-model="f.password"
        :disabled="lock.conn"
        class="input"
        type="password"
        autocomplete="new-password"
        :required="pwRequired"
        :aria-required="pwRequired"
        aria-describedby="sf-password-hint"
        :placeholder="passwordSet && !pwRequired ? t('serverForm.passwordKeep') : ''"
        :aria-invalid="!!err('sf-password')"
      />
      <p v-if="err('sf-password')" class="field-error">{{ err('sf-password') }}</p>
      <p id="sf-password-hint" class="hint">
        {{
          mode === 'edit' && pwRequired
            ? t('serverForm.passwordRequired')
            : passwordSet
              ? t('serverForm.passwordSet')
              : t('serverForm.passwordHint')
        }}
      </p>
    </div>
    <details class="rounded-xl border border-border" data-testid="server-help">
      <summary
        class="flex min-h-11 cursor-pointer items-center justify-between gap-2 px-4 font-semibold [&::-webkit-details-marker]:hidden"
      >
        {{ t('serverForm.helpSummary') }}<ChevronDown :size="18" class="fold flex-none text-muted" aria-hidden="true" />
      </summary>
      <div class="flex flex-col gap-2 border-t border-border p-4">
        <p class="m-0">{{ t('serverForm.helpHost') }}</p>
        <p class="m-0">{{ t('serverForm.helpPort') }}</p>
        <p class="m-0">{{ t('serverForm.helpPassword') }}</p>
      </div>
    </details>
    <div>
      <label class="label" for="sf-tags">{{ t('serverForm.tags') }}</label>
      <ManagedBadge v-if="tagsManaged" id="managed-tags" class="mb-1" />
      <input
        id="sf-tags"
        v-model="f.tags"
        :disabled="lock.tags"
        :aria-describedby="tagsManaged ? 'managed-tags' : undefined"
        class="input"
        autocomplete="off"
        autocapitalize="off"
        placeholder="eu, ranked"
      />
      <p class="hint">
        {{
          fleet.all.length > 1 ? `${t('serverForm.tagsHint')} ${t('serverForm.tagsGrant')}` : t('serverForm.tagsHint')
        }}
      </p>
      <p v-if="tagList.length" class="m-0 mt-1 flex flex-wrap gap-1">
        <span v-for="x in tagList" :key="x" class="badge" dir="auto">#{{ bidiSafe(x) }}</span>
      </p>
    </div>

    <details
      class="rounded-xl border border-border"
      :open="advancedOpen"
      @toggle="advancedOpen = ($event.target as HTMLDetailsElement).open"
    >
      <summary
        class="flex min-h-11 cursor-pointer items-center justify-between gap-2 px-4 font-semibold [&::-webkit-details-marker]:hidden"
      >
        {{ t('serverForm.advanced') }}<ChevronDown :size="18" class="fold flex-none text-muted" aria-hidden="true" />
      </summary>
      <div class="flex flex-col gap-4 border-t border-border p-4">
        <div>
          <label class="label" for="sf-game">{{ t('serverForm.gamePort') }}</label>
          <input
            id="sf-game"
            v-model="f.gamePort"
            :disabled="lock.settings"
            class="input num sm:max-w-40"
            inputmode="numeric"
            autocomplete="off"
            :aria-invalid="!!err('sf-game')"
            aria-describedby="sf-game-hint"
          />
          <p id="sf-game-hint" class="hint">{{ t('serverForm.gamePortHint') }}</p>
        </div>
        <div>
          <label class="label" for="sf-runtime">{{ t('serverForm.runtime') }}</label>
          <select id="sf-runtime" v-model="f.runtime" :disabled="lock.runtime" class="input sm:max-w-64">
            <option value="none">{{ t('runtime.none') }}</option>
            <option value="systemd">{{ t('runtime.systemd') }}</option>
          </select>
          <p class="hint">{{ t('serverForm.runtimeHint') }}</p>
        </div>
        <template v-if="f.runtime === 'systemd'">
          <div>
            <label class="label" for="sf-unit">{{ t('serverForm.unit') }}</label>
            <input
              id="sf-unit"
              v-model="f.unit"
              :disabled="lock.runtime"
              class="input mono"
              autocomplete="off"
              autocapitalize="off"
              spellcheck="false"
              :aria-invalid="!!err('sf-unit')"
            />
          </div>
          <label class="check"
            ><input v-model="f.userUnit" :disabled="lock.runtime" type="checkbox" />{{
              t('serverForm.userUnit')
            }}</label
          >
          <div>
            <label class="label" for="sf-update">{{ t('serverForm.updateCommand') }}</label>
            <input
              id="sf-update"
              v-model="f.updateCommand"
              :disabled="lock.cmd"
              :placeholder="lock.cmd && base?.updateCommandSet ? t('serverForm.commandHidden') : ''"
              class="input mono"
              autocomplete="off"
              autocapitalize="off"
              spellcheck="false"
              :aria-invalid="!!err('sf-update')"
            />
            <p v-if="err('sf-update')" class="field-error">{{ err('sf-update') }}</p>
            <p class="hint">{{ t('serverForm.updateCommandHint') }}</p>
          </div>
          <label class="check"
            ><input v-model="f.autoUpdateWhenEmpty" :disabled="lock.update" type="checkbox" />{{
              t('serverForm.autoUpdate')
            }}</label
          >
        </template>
      </div>
    </details>
    <slot :busy="busy" />
  </form>
</template>
