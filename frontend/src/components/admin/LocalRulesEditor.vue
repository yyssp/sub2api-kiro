<template>
  <section class="space-y-6 border-t border-gray-100 pt-6 dark:border-dark-700" data-test="local-rules-editor">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('admin.riskControl.localRules.title') }}</h3>
        <p class="mt-1 max-w-3xl text-sm leading-6 text-gray-500">{{ t('admin.riskControl.localRules.intro') }}</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <button type="button" class="btn btn-secondary" data-test="load-recommended-rules" :disabled="disabled || loadingRecommended" @click="loadRecommendedRules">{{ t(loadingRecommended ? 'common.loading' : 'admin.riskControl.localRules.loadRecommended') }}</button>
        <button type="button" class="btn btn-secondary" data-test="add-local-rule" :disabled="disabled || rules.length >= 64" @click="addRule">{{ t('admin.riskControl.localRules.addRule') }}</button>
      </div>
    </div>
    <p class="text-xs leading-5 text-gray-500">{{ t('admin.riskControl.localRules.recommendedHint') }}</p>
    <p v-if="recommendedError" class="text-sm text-red-600" role="alert" data-test="recommended-error">{{ recommendedError }}</p>
    <div v-if="recommendedSummary" class="space-y-1 text-sm text-gray-600 dark:text-gray-300" role="status" data-test="recommended-summary">
      <p>{{ t('admin.riskControl.localRules.recommendedSummary', recommendedSummary) }}</p>
      <p class="text-xs text-gray-500">{{ recommendedDescription }}</p>
    </div>
    <p class="text-xs leading-5 text-gray-500">{{ t('admin.riskControl.localRules.matchingHint') }}</p>
    <p v-if="!normalizedRules.length" class="text-sm text-gray-500">{{ t('admin.riskControl.localRules.empty') }}</p>
    <article v-for="(rule, index) in normalizedRules" :key="rule.id" class="space-y-4 border-t border-gray-100 pt-5 dark:border-dark-700" :data-rule-id="rule.id">
      <div class="flex flex-wrap items-center gap-2">
        <input :value="rule.name" class="input min-w-48 flex-1" :aria-label="t('admin.riskControl.localRules.name')" :placeholder="t('admin.riskControl.localRules.name')" :disabled="disabled" @input="patchRule(index, { name: ($event.target as HTMLInputElement).value })" />
        <Select :model-value="rule.action" class="w-36" :options="actions.map(value => ({value, label: t(`admin.riskControl.localRules.actions.${value}`)}))" :aria-label="t('admin.riskControl.localRules.action')" :disabled="disabled" @update:model-value="patchRule(index, {action: $event as LocalContentRule['action']})" />
        <button type="button" class="btn btn-secondary" :disabled="disabled" @click="emit('update:rules', rules.filter((_, i) => i !== index))">{{ t('common.delete') }}</button>
      </div>
      <p class="text-xs leading-5 text-gray-500" data-test="local-rule-summary">{{ ruleSummary(rule) }}</p>
      <div class="flex flex-wrap gap-x-5 gap-y-2">
        <label v-for="scope in scopes" :key="scope" class="inline-flex items-center gap-2 text-sm text-gray-600 dark:text-gray-300">
          <input type="checkbox" :checked="rule.scopes.includes(scope)" :disabled="disabled" @change="toggleScope(index, scope, ($event.target as HTMLInputElement).checked)" />
          {{ t(`admin.riskControl.localRules.scopes.${scope}`) }}
        </label>
      </div>
      <div class="flex flex-wrap items-end gap-3">
        <label class="space-y-1 text-xs text-gray-500">
          <span class="block">{{ t('admin.riskControl.localRules.combine') }}</span>
          <Select :model-value="rule.match" class="w-40" :options="[{value:'all',label:t('admin.riskControl.localRules.all')},{value:'any',label:t('admin.riskControl.localRules.any')}]" :disabled="disabled" @update:model-value="patchRule(index, {match: $event as LocalContentRule['match']})" />
        </label>
        <label class="space-y-1 text-xs text-gray-500">
          <span class="block">{{ t('admin.riskControl.localRules.unit') }}</span>
          <Select :model-value="rule.unit" class="w-36" :options="units.map(value => ({value,label:t(`admin.riskControl.localRules.units.${value}`)}))" :disabled="disabled" @update:model-value="patchRule(index,{unit:$event as LocalContentRule['unit']})" />
        </label>
        <label class="space-y-1 text-xs text-gray-500">
          <span class="block">{{ t('admin.riskControl.localRules.window') }}</span>
          <input :value="rule.window_chars" type="number" min="0" max="4096" class="input w-32" :disabled="disabled" @input="patchRule(index, { window_chars: Number(($event.target as HTMLInputElement).value) })" />
        </label>
      </div>
      <LocalRuleConditions :model-value="rule.conditions" :disabled="disabled" @update:model-value="patchRule(index, { conditions: $event })" />
      <details class="text-sm">
        <summary class="cursor-pointer text-gray-600 dark:text-gray-300">{{ t('admin.riskControl.localRules.advanced', { negatives: rule.not.length, exceptions: rule.exceptions.length }) }}</summary>
        <div class="mt-4 space-y-4">
          <div data-test="current-user-gate">
            <p class="mb-2 text-xs text-gray-500">{{ t('admin.riskControl.localRules.currentUserGateHint') }}</p>
            <label class="mb-2 flex items-center gap-2 text-xs"><input type="checkbox" :checked="rule.latest_user_history_only ?? false" :disabled="disabled" @change="patchRule(index, { latest_user_history_only: ($event.target as HTMLInputElement).checked })" />{{ t('admin.riskControl.localRules.latestUserHistoryOnly') }}</label>
            <LocalRuleConditions :model-value="rule.require_current_user ?? []" :disabled="disabled" @update:model-value="patchRule(index, { require_current_user: $event })" />
          </div>
          <div>
            <p class="mb-2 text-xs text-gray-500">{{ t('admin.riskControl.localRules.notHint') }}</p>
            <LocalRuleConditions :model-value="rule.not" :disabled="disabled" @update:model-value="patchRule(index, { not: $event })" />
          </div>
          <div>
            <p class="mb-2 text-xs text-gray-500">{{ t('admin.riskControl.localRules.exceptionHint') }}</p>
            <LocalRuleConditions :model-value="rule.exceptions" :disabled="disabled" @update:model-value="patchRule(index, { exceptions: $event })" />
          </div>
        </div>
      </details>
    </article>

    <div class="space-y-3 border-t border-gray-100 pt-5 dark:border-dark-700">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.riskControl.localRules.keywordExceptions') }}</h4>
        <button type="button" class="text-sm font-medium text-primary-600 disabled:opacity-50" data-test="add-keyword-exception" :disabled="disabled || keywordExceptions.length >= 256" @click="addKeywordException">{{ t('admin.riskControl.localRules.addException') }}</button>
      </div>
      <p class="text-xs leading-5 text-gray-500">{{ t('admin.riskControl.localRules.keywordExceptionHint') }}</p>
      <div v-for="(exception, index) in keywordExceptions" :key="index" class="space-y-2" data-test="keyword-exception">
        <div class="flex items-center gap-2">
          <input :value="exception.keyword" class="input flex-1" :aria-label="t('admin.riskControl.localRules.targetKeyword')" :placeholder="t('admin.riskControl.localRules.targetKeyword')" :disabled="disabled" @input="patchKeywordException(index, { keyword: ($event.target as HTMLInputElement).value })" />
          <button type="button" class="btn btn-secondary" :disabled="disabled" @click="emit('update:keywordExceptions', keywordExceptions.filter((_, i) => i !== index))">{{ t('common.delete') }}</button>
        </div>
        <LocalRuleConditions :model-value="[exception.condition]" :disabled="disabled" single @update:model-value="replaceKeywordCondition(index, $event)" />
      </div>
    </div>

    <div class="space-y-3 border-t border-gray-100 pt-5 dark:border-dark-700" data-test="local-rules-preview">
      <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.riskControl.localRules.previewTitle') }}</h4>
      <p class="text-xs leading-5 text-gray-500">{{ t('admin.riskControl.localRules.previewHint') }}</p>
      <div class="flex flex-wrap gap-3">
        <Select v-model="previewFormat" class="w-40" :aria-label="t('admin.riskControl.localRules.previewFormat')" :options="[{value:'text',label:t('admin.riskControl.localRules.text')},{value:'json',label:t('admin.riskControl.localRules.requestJson')}]" />
        <Select v-model="previewProtocol" class="w-48" :aria-label="t('admin.riskControl.localRules.protocol')" :options="[{value:'anthropic_messages',label:'Anthropic Messages'},{value:'openai_chat_completions',label:'OpenAI Chat'},{value:'openai_responses',label:'OpenAI Responses'},{value:'gemini',label:'Gemini'}]" />
      </div>
      <textarea v-model="previewInput" class="input min-h-32 font-mono text-sm" :aria-label="t('admin.riskControl.localRules.previewInput')" :placeholder="t('admin.riskControl.localRules.previewInput')" data-test="local-preview-input"></textarea>
      <button type="button" class="btn btn-secondary" :disabled="previewing || !previewInput.trim()" data-test="run-local-preview" @click="runPreview">{{ t(previewing ? 'common.processing' : 'admin.riskControl.localRules.runPreview') }}</button>
      <p v-if="previewError" class="text-sm text-red-600" role="alert">{{ previewError }}</p>
      <div v-if="previewResult" class="space-y-2" role="status">
        <p class="text-sm font-semibold" :class="previewResult.error ? 'text-amber-700' : previewResult.blocked ? 'text-red-600' : 'text-emerald-600'">{{ t(previewResult.error ? 'admin.riskControl.localRules.resultIncomplete' : previewResult.blocked ? 'admin.riskControl.localRules.resultBlock' : 'admin.riskControl.localRules.resultContinue') }}</p>
        <p class="text-xs text-gray-500">{{ previewResult.note }}</p>
        <p v-if="previewResult.error" class="text-sm text-red-600" role="alert">{{ t('admin.riskControl.localRules.scanIncomplete') }} {{ previewResult.error }}</p>
        <p v-if="previewResult.truncated" class="text-xs text-amber-700">{{ t('admin.riskControl.localRules.truncated') }}</p>
        <p v-if="!previewResult.hits.length && !previewResult.error" class="text-sm text-gray-500">{{ t('admin.riskControl.localRules.noHits') }}</p>
        <div v-for="(hit, index) in previewResult.hits" :key="index" class="space-y-1 border-l-2 pl-3 text-sm" :class="hit.exempted ? 'border-emerald-300' : 'border-gray-300 dark:border-dark-600'" data-test="local-preview-hit">
          <p class="font-medium text-gray-800 dark:text-gray-200">{{ hit.name || hit.rule_id }} · {{ t(hit.exempted ? 'admin.riskControl.localRules.exempted' : `admin.riskControl.localRules.actions.${hit.action}`) }}</p>
          <p class="text-xs text-gray-500">{{ t(`admin.riskControl.localRules.scopes.${hit.source}`) }} · {{ t('admin.riskControl.localRules.position', { message: hit.message_index, start: hit.start, end: hit.end }) }}</p>
          <pre class="whitespace-pre-wrap break-words font-mono text-xs text-gray-600 dark:text-gray-300">{{ hit.matched }}</pre>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { KeywordException, LocalContentRule, LocalRulesPreviewResult, LocalRuleScope, LocalTextCondition } from '@/api/admin/riskControl'
import { extractApiErrorMessage } from '@/utils/apiError'
import { normalizeKeywordExceptions, normalizeLocalRules } from '@/utils/localModerationRules'
import LocalRuleConditions from './LocalRuleConditions.vue'
import Select from '@/components/common/Select.vue'

const props = defineProps<{ rules: LocalContentRule[]; keywordExceptions: KeywordException[]; blockedKeywords: string[]; disabled?: boolean }>()
const emit = defineEmits<{ 'update:rules': [rules: LocalContentRule[]]; 'update:keywordExceptions': [exceptions: KeywordException[]] }>()
const { t } = useI18n()
const normalizedRules = computed(() => normalizeLocalRules(props.rules))
const scopes: LocalRuleScope[] = ['system', 'current_user', 'user_history', 'tool_results', 'tool_names']
const units: LocalContentRule['unit'][] = ['sentence', 'paragraph', 'message']
const actions: LocalContentRule['action'][] = ['observe', 'block', 'off']
const previewInput = ref('')
const previewFormat = ref('text')
const previewProtocol = ref('anthropic_messages')
const previewing = ref(false)
const previewError = ref('')
const previewResult = ref<LocalRulesPreviewResult | null>(null)
const loadingRecommended = ref(false)
const recommendedError = ref('')
const recommendedSummary = ref<{ added: number; existing: number; exceptions: number; version: string } | null>(null)
const recommendedDescription = ref('')
let previewVersion = 0
watch(() => [props.rules, props.keywordExceptions, props.blockedKeywords, previewInput.value, previewProtocol.value, previewFormat.value], () => {
  previewVersion++
  previewResult.value = null
  previewError.value = ''
}, { deep: true })
function addRule() {
  const id = globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
  emit('update:rules', [...normalizedRules.value, { id: `rule-${id}`, name: t('admin.riskControl.localRules.newName'), action: 'observe', scopes: ['system', 'current_user'], match: 'all', unit: 'sentence', window_chars: 0, conditions: [{ type: 'contains', value: '', case_sensitive: false }], not: [], exceptions: [] }])
}
function patchRule(index: number, patch: Partial<LocalContentRule>) {
  emit('update:rules', normalizedRules.value.map((rule, i) => i === index ? { ...rule, ...patch } : rule))
}
function toggleScope(index: number, scope: LocalRuleScope, checked: boolean) {
  const selected = normalizedRules.value[index]!.scopes
  patchRule(index, { scopes: checked ? [...selected, scope] : selected.filter(item => item !== scope) })
}
function addKeywordException() {
  emit('update:keywordExceptions', [...props.keywordExceptions, { keyword: '', condition: { type: 'contains', value: '', case_sensitive: false } }])
}
function patchKeywordException(index: number, patch: Partial<KeywordException>) {
  emit('update:keywordExceptions', props.keywordExceptions.map((item, i) => i === index ? { ...item, ...patch } : item))
}
function replaceKeywordCondition(index: number, conditions: LocalTextCondition[]) {
  if (!conditions.length) emit('update:keywordExceptions', props.keywordExceptions.filter((_, i) => i !== index))
  else patchKeywordException(index, { condition: conditions[conditions.length - 1]! })
}
function ruleSummary(rule: LocalContentRule) {
  return t('admin.riskControl.localRules.summary', { scopes: rule.scopes.map(scope => t(`admin.riskControl.localRules.scopes.${scope}`)).join(' / '), combine: t(`admin.riskControl.localRules.${rule.match}`), count: rule.conditions.length, unit: t(`admin.riskControl.localRules.units.${rule.unit}`), action: t(`admin.riskControl.localRules.actions.${rule.action}`) })
}
function exceptionKey(exception: KeywordException) {
  return JSON.stringify([exception.keyword.trim().toLowerCase(), exception.condition.type, exception.condition.value, exception.condition.case_sensitive])
}
async function loadRecommendedRules() {
  if (props.disabled || loadingRecommended.value) return
  loadingRecommended.value = true
  recommendedError.value = ''
  recommendedSummary.value = null
  try {
    const recommended = await adminAPI.riskControl.getRecommendedLocalRules()
    if (props.disabled) return
    const currentRules = normalizedRules.value
    const ids = new Set(currentRules.map(rule => rule.id))
    const additions: LocalContentRule[] = []
    let existing = 0
    for (const rule of recommended.local_rules) {
      if (ids.has(rule.id)) existing++
      else {
        additions.push(rule)
        ids.add(rule.id)
      }
    }
    const currentExceptions = normalizeKeywordExceptions(props.keywordExceptions)
    const keys = new Set(currentExceptions.map(exceptionKey))
    const exceptionAdditions = recommended.keyword_exceptions.filter(exception => {
      const key = exceptionKey(exception)
      if (keys.has(key)) return false
      keys.add(key)
      return true
    })
    if (currentRules.length + additions.length > 64 || currentExceptions.length + exceptionAdditions.length > 256) {
      recommendedError.value = t('admin.riskControl.localRules.recommendedLimit')
      return
    }
    if (additions.length) emit('update:rules', [...currentRules, ...additions])
    if (exceptionAdditions.length) emit('update:keywordExceptions', [...currentExceptions, ...exceptionAdditions])
    recommendedSummary.value = { added: additions.length, existing, exceptions: exceptionAdditions.length, version: recommended.version }
    recommendedDescription.value = recommended.description
  } catch (error) {
    recommendedError.value = extractApiErrorMessage(error, t('admin.riskControl.localRules.recommendedFailed'))
  } finally {
    loadingRecommended.value = false
  }
}
async function runPreview() {
  const version = ++previewVersion
  previewing.value = true
  previewError.value = ''
  previewResult.value = null
  try {
    let body: Record<string, unknown> | undefined
    if (previewFormat.value === 'json') {
      const parsed: unknown = JSON.parse(previewInput.value)
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new SyntaxError('Expected a JSON object')
      body = parsed as Record<string, unknown>
    }
    const result = await adminAPI.riskControl.previewLocalRules({ local_rules: JSON.parse(JSON.stringify(props.rules)), keyword_exceptions: JSON.parse(JSON.stringify(props.keywordExceptions)), blocked_keywords: [...props.blockedKeywords], protocol: previewProtocol.value, provider: previewProtocol.value.startsWith('openai') ? 'openai' : previewProtocol.value === 'gemini' ? 'gemini' : 'anthropic', ...(body ? { body } : { text: previewInput.value }) })
    if (version === previewVersion) previewResult.value = result
  } catch (error) {
    if (version === previewVersion) previewError.value = error instanceof SyntaxError ? t('admin.riskControl.localRules.invalidJson') : extractApiErrorMessage(error, t('admin.riskControl.localRules.previewFailed'))
  } finally {
    previewing.value = false
  }
}
</script>
