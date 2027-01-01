<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
<script setup lang="ts">
import { bidiSafe } from '../../i18n/bidi'
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../../components/PageHeader.vue'
import { CircleCheck, Download, RefreshCw, Save, TriangleAlert, Upload } from 'lucide-vue-next'
import {
  api,
  configExportUrl,
  isMock,
  type ConfigAnswer,
  type ConfigChange,
  type ConfigPending,
  type ConfigProblem,
} from '../../api'
import { errorMessage, isoList } from '../../i18n'
import { confirm } from '../../components/confirm'
import { byteLength, CONFIG_MAX_BYTES, offsetOf } from '../../lib/configText'
import { fmtDateTime } from '../../lib/format'
import { reauthed } from '../../lib/adminReauth'
import ProblemList from '../../components/ProblemList.vue'
import { useToasts } from '../../stores/toast'

const { t } = useI18n()
const toasts = useToasts()
const cfg = ref<ConfigAnswer | null>(null)
const loadError = ref('')
const draft = ref('') // what the person edits; never replaced by a failed request
const busy = ref<'' | 'check' | 'apply' | 'reload' | 'host'>('')
const editor = ref<HTMLTextAreaElement>()
const fileInput = ref<HTMLInputElement>()
const problems = ref<ConfigProblem[]>([]) // of the last check or refused upload
const changes = ref<ConfigChange[] | null>(null) // planned changes of the last successful check
const checkPending = ref<ConfigPending[]>([])
const checkWarnings = ref<ConfigProblem[]>([])
const notice = ref('') // a plain refusal (read-only, no file, too big)
const checked = ref(false)

const status = computed(() => cfg.value?.status)
const readOnly = computed(() => !!status.value?.readOnly)
const owned = computed(() => cfg.value?.owned ?? [])
const dirty = computed(() => draft.value !== (cfg.value?.content ?? ''))
const pending = computed(() => (checked.value ? checkPending.value : (status.value?.pending ?? [])))
const warnings = computed(() => (checked.value ? checkWarnings.value : (status.value?.warnings ?? [])))

const SOURCE: Record<string, string> = { flag: 'config.sourceFlag', ui: 'config.sourceUi', none: 'config.sourceNone' }
const TRIGGER: Record<string, string> = {
  start: 'config.trigger_start',
  SIGHUP: 'config.trigger_sighup',
  'file change': 'config.trigger_fileChange',
  button: 'config.trigger_button',
  'waiting users': 'config.trigger_waiting',
  upload: 'config.trigger_upload',
  'host mode': 'config.trigger_hostMode',
}
const KIND: Record<string, string> = {
  role: 'config.kind_role',
  binding: 'config.kind_binding',
  provider: 'config.kind_provider',
  tags: 'config.kind_tags',
  setting: 'config.kind_setting',
  token: 'config.kind_token',
}
const ACTION: Record<string, string> = {
  create: 'config.action_create',
  update: 'config.action_update',
  adopt: 'config.action_adopt',
  delete: 'config.action_delete',
  release: 'config.action_release',
  revoke: 'config.action_revoke',
  own: 'config.action_own',
}
const OWNED: Record<string, string> = {
  localLogin: 'config.owned_localLogin',
  identifierRetentionDays: 'config.owned_identifierRetentionDays',
}
const word = (map: Record<string, string>, k: string) => (map[k] ? t(map[k]) : k)

async function load() {
  loadError.value = ''
  try {
    const a = await api.config()
    cfg.value = a
    draft.value = a.content ?? ''
    clearCheck()
  } catch (e) {
    loadError.value = errorMessage(e)
  }
}
onMounted(load)

function clearCheck() {
  problems.value = []
  changes.value = null
  checkPending.value = []
  checkWarnings.value = []
  checked.value = false
  notice.value = ''
}
const sizeOk = () => {
  if (byteLength(draft.value) <= CONFIG_MAX_BYTES) return true
  notice.value = t('config.tooBig', { kib: CONFIG_MAX_BYTES / 1024 })
  return false
}
/** the problems of a 422 answer (they sit next to `error` in the body) */
const problemsOf = (e: unknown): ConfigProblem[] | null => {
  const b = (e as { body?: { problems?: ConfigProblem[] } }).body
  return (e as { code?: string }).code === 'config_invalid' && Array.isArray(b?.problems) ? b!.problems : null
}

async function upload(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  clearCheck()
  if (file.size > CONFIG_MAX_BYTES) {
    notice.value = t('config.tooBig', { kib: CONFIG_MAX_BYTES / 1024 })
    return
  }
  try {
    draft.value = await file.text()
    toasts.info(t('config.loadedFile', { name: file.name }))
  } catch {
    notice.value = t('config.readFailed')
  }
}

async function check() {
  clearCheck()
  if (!sizeOk()) return
  busy.value = 'check'
  try {
    const r = await api.validateConfig(draft.value)
    checked.value = true
    problems.value = r.problems
    changes.value = r.ok ? r.changes : null
    checkPending.value = r.pending
    checkWarnings.value = r.warnings
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function apply() {
  clearCheck()
  if (!sizeOk()) return
  busy.value = 'apply'
  try {
    if (!(await reauthed(() => api.applyConfig(draft.value)))) return // cancelled: the draft stays
    toasts.ok(t('config.applied'))
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

/** a refused request: the draft stays as it is */
function fail(e: unknown) {
  const ps = problemsOf(e)
  if (ps) {
    problems.value = ps
    checked.value = true
    return
  }
  if ((e as { code?: string }).code === 'config_readonly') {
    notice.value = errorMessage(e)
    void load()
    return
  }
  notice.value = errorMessage(e)
}

async function reload() {
  busy.value = 'reload'
  notice.value = ''
  try {
    const r = await api.reloadConfig()
    if (cfg.value) cfg.value = { ...cfg.value, status: r.status }
    await load()
    if (r.status.error) toasts.error(t('config.reloadRefused'))
    else toasts.ok(t('config.reloaded'))
  } catch (e) {
    notice.value = errorMessage(e)
  } finally {
    busy.value = ''
  }
}

async function hostMode() {
  if (
    !(await confirm({
      title: t('config.hostModeConfirmTitle'),
      body: t('config.hostModeConfirmBody'),
      confirmLabel: t('config.hostModeConfirmLabel'),
      danger: true,
    }))
  )
    return
  busy.value = 'host'
  notice.value = ''
  try {
    const sent = await reauthed(() => api.configHostMode())
    if (!sent) return
    const r = sent.value
    if (cfg.value) cfg.value = { ...cfg.value, status: r.status }
    await load()
    toasts.ok(t('config.hostModeDone'))
  } catch (e) {
    notice.value = errorMessage(e)
  } finally {
    busy.value = ''
  }
}

async function goto(p: ConfigProblem) {
  const ta = editor.value
  if (!ta) return
  const start = offsetOf(draft.value, p.line, p.column)
  const end = Math.max(
    start,
    draft.value.slice(start).search(/\r\n|\n|\r/) < 0
      ? draft.value.length
      : start + draft.value.slice(start).search(/\r\n|\n|\r/),
  )
  ta.focus()
  ta.setSelectionRange(start, Math.max(end, start))
  await nextTick()
  const lh = parseFloat(getComputedStyle(ta).lineHeight) || 22
  ta.scrollTop = Math.max(0, (p.line - 3) * lh)
  ta.scrollIntoView({ block: 'nearest' })
}

async function exportMock() {
  try {
    const { text } = await api.mockConfigExport()
    const url = URL.createObjectURL(new Blob([text], { type: 'application/yaml' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'rcon-commander-config.yaml'
    a.click()
    URL.revokeObjectURL(url)
  } catch (e) {
    toasts.error(errorMessage(e))
  }
}
</script>

<template>
  <section class="mx-auto flex max-w-4xl flex-col gap-3 lg:gap-5">
    <PageHeader flush :title="t('config.title')" :intro="t('config.intro')" />

    <div v-if="loadError" class="card flex flex-wrap items-center gap-3 p-4" role="alert">
      <span class="flex-1">{{ loadError }}</span><button type="button" class="btn" @click="load">
        {{ t('common.retry') }}
      </button>
    </div>
    <div v-else-if="!cfg || !status" class="flex flex-col gap-2" aria-busy="true">
      <div class="skeleton h-40" />
      <div class="skeleton h-64" />
    </div>
    <template v-else>
      <!-- status -->
      <div class="card flex flex-col gap-3 p-4" data-testid="config-status">
        <h2 class="m-0 text-lg font-bold">{{ t('config.status') }}</h2>
        <p class="m-0 font-semibold" data-testid="config-source">
          {{ t(SOURCE[status.source] ?? 'config.sourceNone') }}
        </p>
        <p v-if="status.source === 'flag'" class="m-0 text-muted">{{ t('config.sourceFlagHint') }}</p>
        <p v-else-if="status.source === 'none'" class="m-0 text-muted">{{ t('config.sourceNoneHint') }}</p>
        <dl class="m-0 grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-x-4 gap-y-1 lg:grid-cols-[auto_1fr]">
          <template v-if="status.path"
            ><dt class="text-muted">{{ t('config.path') }}</dt>
            <dd class="m-0 mono break-all">{{ status.path }}</dd></template
          >
          <template v-if="status.appliedAt"
            ><dt class="text-muted">{{ t('config.appliedAt') }}</dt>
            <dd class="m-0">{{ fmtDateTime(status.appliedAt) }}</dd></template
          >
          <template v-if="status.trigger"
            ><dt class="text-muted">{{ t('config.trigger') }}</dt>
            <dd class="m-0">{{ word(TRIGGER, status.trigger) }}</dd></template
          >
          <template v-if="status.appliedAt"
            ><dt class="text-muted">{{ t('config.changes') }}</dt>
            <dd class="m-0">{{ status.changes }}</dd></template
          >
          <template v-if="status.hash"
            ><dt class="text-muted">{{ t('config.hash') }}</dt>
            <dd class="m-0 mono">{{ status.hash.slice(0, 12) }}</dd></template
          >
          <dt class="text-muted">{{ t('config.managedObjects') }}</dt>
          <dd class="m-0 flex flex-wrap gap-1" data-testid="config-managed">
            <span class="badge">{{ t('config.managedRoles') }} {{ cfg.managed.roles }}</span>
            <span class="badge">{{ t('config.managedBindings') }} {{ cfg.managed.bindings }}</span>
            <span class="badge">{{ t('config.managedProviders') }} {{ cfg.managed.providers }}</span>
            <span class="badge">{{ t('config.managedTags') }} {{ cfg.managed.serverTags }}</span>
          </dd>
          <dt class="text-muted">{{ t('config.ownedSettings') }}</dt>
          <dd class="m-0" data-testid="config-owned">
            {{
              cfg.brokenState
                ? t('errors.config_state_broken', { key: cfg.brokenState })
                : owned.length
                  ? isoList(owned.map((o) => word(OWNED, o)))
                  : t('config.ownedNone')
            }}
          </dd>
        </dl>
      </div>

      <!-- the last file that was refused -->
      <div v-if="status.error" class="rounded-xl border border-danger-text p-4" role="alert" data-testid="config-error">
        <p class="m-0 flex items-center gap-2 font-bold text-danger-text">
          <TriangleAlert :size="18" aria-hidden="true" />{{ t('config.refused') }}
        </p>
        <p class="mb-3 mt-1 text-muted">{{ t('config.refusedHint', { when: fmtDateTime(status.error.at) }) }}</p>
        <ProblemList :problems="status.error.problems" />
      </div>

      <div v-if="pending.length" class="card p-4" data-testid="config-pending">
        <h2 class="m-0 text-lg font-bold">{{ t('config.pending') }}</h2>
        <p class="mb-2 mt-1 max-w-prose text-muted">{{ t('config.pendingHint') }}</p>
        <ul class="m-0 flex list-none flex-col gap-1 p-0">
          <li v-for="(p, i) in pending" :key="i" class="flex flex-wrap items-baseline gap-x-2">
            <span class="badge">{{ p.kind === 'user' ? t('config.pendingUser') : t('config.pendingServer') }}</span><b
              class="mono break-all"
              >{{ bidiSafe(p.name) }}</b
            ><span class="text-muted">{{ t('config.atLine', { line: p.line }) }}</span>
          </li>
        </ul>
      </div>
      <div v-if="warnings.length" class="card p-4" data-testid="config-warnings">
        <h2 class="m-0 text-lg font-bold">{{ t('config.warnings') }}</h2>
        <div class="mt-2"><ProblemList :problems="warnings" :jump="checked" @goto="goto" /></div>
      </div>

      <!-- editor -->
      <div class="card flex flex-col gap-3 p-4">
        <h2 class="m-0 text-lg font-bold">{{ t('config.editor') }}</h2>
        <p v-if="readOnly" id="config-ro" class="m-0 max-w-prose text-muted" role="note" data-testid="config-readonly">
          {{ t('config.readOnly') }}
        </p>
        <p v-else-if="status.source === 'none'" class="m-0 max-w-prose text-muted">{{ t('config.noFile') }}</p>
        <p v-if="!readOnly" class="m-0 max-w-prose text-muted" data-testid="config-upload-rules">
          {{ t('config.uploadRules') }}
        </p>
        <div>
          <label class="label" for="config-text">{{ t('config.fileLabel') }}</label>
          <textarea
            id="config-text"
            ref="editor"
            v-model="draft"
            class="input mono min-h-72 w-full resize-y whitespace-pre"
            style="line-height: 1.5; tab-size: 2; overflow: auto"
            rows="16"
            wrap="off"
            spellcheck="false"
            autocomplete="off"
            autocapitalize="off"
            :readonly="readOnly"
            :aria-describedby="readOnly ? 'config-ro' : 'config-hint'"
            data-testid="config-text"
          />
          <p v-if="!readOnly" id="config-hint" class="hint">
            {{ t('config.fileHint', { kib: CONFIG_MAX_BYTES / 1024 }) }}
          </p>
        </div>

        <p v-if="cfg.contentError" class="field-error !mt-0" role="alert" data-testid="config-content-error">
          {{
            t('config.contentError', {
              message: cfg.contentError.message,
              line: cfg.contentError.line,
              column: cfg.contentError.column,
            })
          }}
        </p>
        <p v-if="notice" class="field-error !mt-0" role="alert" data-testid="config-notice">{{ notice }}</p>

        <div v-if="checked" class="flex flex-col gap-2" data-testid="config-result">
          <template v-if="problems.length">
            <p class="m-0 flex items-center gap-2 font-bold text-danger-text" role="alert">
              <TriangleAlert :size="18" aria-hidden="true" />{{
                t('config.problems', { n: problems.length }, problems.length)
              }}
            </p>
            <ProblemList :problems="problems" jump @goto="goto" />
          </template>
          <template v-else>
            <p class="m-0 flex items-center gap-2 font-bold text-ok" role="status">
              <CircleCheck :size="18" aria-hidden="true" />{{
                changes?.length ? t('config.checkOk', { n: changes.length }, changes.length) : t('config.checkNoChange')
              }}
            </p>
            <ul v-if="changes?.length" class="m-0 flex list-none flex-col gap-1 p-0" data-testid="config-changes">
              <li v-for="(c, i) in changes" :key="i" class="flex flex-wrap items-baseline gap-x-2">
                <span class="badge">{{ word(ACTION, c.action) }}</span><span>{{ word(KIND, c.kind) }}</span
                ><b class="mono break-all">{{ bidiSafe(c.name) }}</b>
              </li>
            </ul>
          </template>
        </div>

        <div class="flex flex-wrap gap-2">
          <template v-if="!readOnly">
            <input
              ref="fileInput"
              type="file"
              class="sr-only"
              tabindex="-1"
              aria-hidden="true"
              accept=".yaml,.yml,.txt,text/*,application/yaml"
              data-testid="config-file"
              @change="upload"
            />
            <button type="button" class="btn" :disabled="!!busy" @click="fileInput?.click()">
              <Upload :size="18" aria-hidden="true" />{{ t('config.upload') }}
            </button>
            <button type="button" class="btn" :disabled="!!busy" data-testid="config-check" @click="check">
              <CircleCheck :size="18" aria-hidden="true" />{{ t('config.check') }}
            </button>
            <button type="button" class="btn btn-primary" :disabled="!!busy" data-testid="config-apply" @click="apply">
              <Save :size="18" aria-hidden="true" />{{ t('config.apply') }}
            </button>
          </template>
          <button
            v-if="status.source !== 'none'"
            type="button"
            class="btn"
            :disabled="!!busy"
            data-testid="config-reload"
            @click="reload"
          >
            <RefreshCw :size="18" aria-hidden="true" />{{ t('config.reload') }}
          </button>
        </div>
        <p v-if="!readOnly && dirty" class="hint !mt-0" role="status">{{ t('config.unsaved') }}</p>
      </div>

      <!-- a stored upload runs with its uploader's grants until a Super admin switches it to host mode -->
      <div v-if="status.uploaded" class="card flex flex-col gap-2 p-4" data-testid="config-hostmode">
        <h2 class="m-0 text-lg font-bold">{{ t('config.hostModeTitle') }}</h2>
        <p class="m-0 max-w-prose text-muted">{{ t('config.hostModeHint') }}</p>
        <button
          type="button"
          class="btn self-start"
          :disabled="!!busy"
          data-testid="config-hostmode-button"
          @click="hostMode"
        >
          <RefreshCw :size="18" aria-hidden="true" />{{ t('config.hostModeButton') }}
        </button>
      </div>

      <!-- export -->
      <div class="card flex flex-col gap-2 p-4">
        <h2 class="m-0 text-lg font-bold">{{ t('config.export') }}</h2>
        <p class="m-0 max-w-prose text-muted">{{ t('config.exportHint') }}</p>
        <a
          :href="configExportUrl"
          download="rcon-commander-config.yaml"
          class="btn self-start no-underline"
          data-testid="config-export"
          @click="isMock && ($event.preventDefault(), exportMock())"
          ><Download :size="18" aria-hidden="true" />{{ t('config.exportButton') }}</a
        >
      </div>

      <!-- retention lives on its own page -->
      <p class="m-0 max-w-prose text-muted">
        <RouterLink to="/retention" data-testid="config-retention-link">{{ t('config.retentionLink') }}</RouterLink>
      </p>
    </template>
  </section>
</template>
