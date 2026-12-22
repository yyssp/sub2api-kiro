<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import type { ModerationInputScope, ModerationProtectionConfig } from '@/api/admin/riskControl'

const props = defineProps<{ modelValue: ModerationProtectionConfig; engine: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: ModerationProtectionConfig] }>()
const { t } = useI18n()
const label = (key: string) => t(`admin.riskControl.protection.${key}`)
const scopeOptions: { value: ModerationInputScope; label: string }[] = [
  { value: 'current_user', label: 'current' },
  { value: 'system', label: 'system' },
  { value: 'user_history', label: 'userHistory' },
  { value: 'assistant_history', label: 'assistantHistory' },
  { value: 'tool_names', label: 'toolNames' },
  { value: 'tool_definitions', label: 'toolDefinitions' },
  { value: 'tool_arguments', label: 'toolArguments' },
  { value: 'tool_results', label: 'toolResults' },
]
function patch<K extends keyof ModerationProtectionConfig>(key: K, value: ModerationProtectionConfig[K]) {
  emit('update:modelValue', { ...props.modelValue, [key]: value })
}
function toggleScope(scope: ModerationInputScope, enabled: boolean) {
  const selected = props.modelValue.input_scopes ?? ['current_user']
  if (!enabled && selected.length <= 1) return
  const next = enabled ? [...new Set([...selected, scope])] : selected.filter(value => value !== scope)
  patch('input_scopes', next)
}
function number(key: 'max_encoded_bytes' | 'max_input_runes' | 'chunk_runes' | 'deadline_ms' | 'cache_ttl_sec' | 'cache_max_entries' | 'requests_per_minute' | 'max_concurrency' | 'queue_wait_ms' | 'min_block_score', e: Event) {
  patch(key, Number((e.target as HTMLInputElement).value))
}
function rule(index: number, key: 'id' | 'instruction' | 'threshold', e: Event) {
  const rules = props.modelValue.semantic_rules.map(item => ({ ...item }))
  rules[index] = { ...rules[index]!, [key]: key === 'threshold' ? Number((e.target as HTMLInputElement).value) : (e.target as HTMLInputElement).value }
  patch('semantic_rules', rules)
}
</script>

<template>
  <section class="space-y-4 rounded-xl border border-gray-200 p-4 dark:border-dark-700" data-test="moderation-protection">
    <h3 class="font-semibold">{{ label('title') }}</h3>
    <p class="text-xs text-gray-500">{{ label('hint') }}</p>
    <label class="flex gap-2"><input type="checkbox" :checked="modelValue.enabled" data-test="protection-enabled" @change="patch('enabled', ($event.target as HTMLInputElement).checked)" />{{ label('enabled') }}</label>
    <div v-if="modelValue.enabled" class="space-y-4">
      <div class="grid gap-4 md:grid-cols-2">
        <label>{{ label('failure') }}<Select class="mt-1" :model-value="modelValue.failure_policy" :options="[{value: 'block', label: label('block')}, {value: 'allow', label: label('allow')}]" @update:model-value="patch('failure_policy', $event as 'allow' | 'block')" /></label>
      </div>
      <fieldset class="space-y-2" data-test="protection-scopes">
        <legend class="text-sm font-medium">{{ label('scope') }}</legend>
        <p class="text-xs text-gray-500">{{ label('scopeHint') }}</p>
        <div class="grid gap-2 sm:grid-cols-2">
          <label v-for="option in scopeOptions" :key="option.value" class="flex items-start gap-2">
            <input type="checkbox" :checked="(modelValue.input_scopes ?? ['current_user']).includes(option.value)" :disabled="(modelValue.input_scopes ?? ['current_user']).length === 1 && (modelValue.input_scopes ?? ['current_user']).includes(option.value)" :data-test="`scope-${option.value}`" @change="toggleScope(option.value, ($event.target as HTMLInputElement).checked)" />
            <span>{{ label(`scopes.${option.label}`) }}</span>
          </label>
        </div>
        <label class="flex items-start gap-2">
          <input type="checkbox" data-test="audit-images" :checked="!modelValue.exclude_images" @change="patch('exclude_images', !($event.target as HTMLInputElement).checked)" />
          <span>{{ label('images') }}</span>
        </label>
        <p class="text-xs text-gray-500">{{ label('imagesHint') }}</p>
      </fieldset>
      <label>{{ label('scoreFloor') }}<input class="input mt-1" data-test="protection-score-floor" type="number" min="0.01" max="1" step="0.01" :value="modelValue.min_block_score" @input="number('min_block_score', $event)" /></label>
      <p class="text-xs text-gray-500">{{ label('scoreFloorHint') }}</p>
      <label class="flex gap-2"><input type="checkbox" :checked="modelValue.non_retryable" @change="patch('non_retryable', ($event.target as HTMLInputElement).checked)" />{{ label('stop') }}</label>
      <p class="text-xs text-gray-500">{{ label('stopHint') }}</p>
      <label class="flex gap-2"><input type="checkbox" :checked="modelValue.decode_base64" @change="patch('decode_base64', ($event.target as HTMLInputElement).checked)" />{{ label('decode') }}</label>
      <label v-if="modelValue.decode_base64" class="block">{{ label('maxEncoded') }}
        <input class="input mt-1" data-test="max-encoded-bytes" type="number" min="1" :value="modelValue.max_encoded_bytes ?? 262144" @input="number('max_encoded_bytes', $event)" />
      </label>
      <div class="grid gap-4 md:grid-cols-3">
        <label>{{ label('max') }}<input class="input mt-1" type="number" min="512" data-test="protection-max-input" :value="modelValue.max_input_runes" @input="number('max_input_runes', $event)" /></label>
        <label>{{ label('chunk') }}<input class="input mt-1" type="number" min="512" max="12000" :value="modelValue.chunk_runes" @input="number('chunk_runes', $event)" /></label>
        <label>{{ label('deadline') }}<input class="input mt-1" type="number" min="500" :value="modelValue.deadline_ms" @input="number('deadline_ms', $event)" /></label>
      </div>
      <label class="flex gap-2"><input type="checkbox" :checked="modelValue.cache_enabled" data-test="protection-cache" @change="patch('cache_enabled', ($event.target as HTMLInputElement).checked)" />{{ label('cache') }}</label>
	  <p class="text-xs text-gray-500">{{ label('capacityHint') }}</p>
	  <div class="grid gap-4 md:grid-cols-3">
	    <label>{{ label('rpm') }}<input class="input mt-1" data-test="protection-rpm" type="number" min="0" max="60000" :value="modelValue.requests_per_minute" @input="number('requests_per_minute', $event)" /></label>
	    <label>{{ label('concurrency') }}<input class="input mt-1" type="number" min="0" data-test="protection-concurrency" :value="modelValue.max_concurrency" @input="number('max_concurrency', $event)" /></label>
    <label>{{ label('queueWait') }}<input class="input mt-1" type="number" min="1" :value="modelValue.queue_wait_ms" @input="number('queue_wait_ms', $event)" /></label>
	  </div>
      <div v-if="modelValue.cache_enabled" class="grid gap-4 md:grid-cols-2">
        <label>{{ label('ttl') }}<input class="input mt-1" type="number" min="1" max="300" :value="modelValue.cache_ttl_sec" @input="number('cache_ttl_sec', $event)" /></label>
        <label>{{ label('entries') }}<input class="input mt-1" type="number" min="1" max="10000" :value="modelValue.cache_max_entries" @input="number('cache_max_entries', $event)" /></label>
      </div>
      <div v-if="engine === 'typesafe'" class="space-y-3">
        <h4 class="font-medium">{{ label('rules') }}</h4><p class="text-xs text-gray-500">{{ label('rulesHint') }}</p>
        <div v-for="(item, index) in modelValue.semantic_rules" :key="index" class="space-y-2 rounded border p-3 dark:border-dark-700">
          <label>{{ label('id') }}<input class="input" :value="item.id" maxlength="48" @input="rule(index, 'id', $event)" /></label>
          <label>{{ label('instruction') }}<textarea class="input" :value="item.instruction" maxlength="4096" @input="rule(index, 'instruction', $event)" /></label>
          <label>{{ label('threshold') }}<input class="input" type="number" min="0.01" max="1" step="0.01" :value="item.threshold" @input="rule(index, 'threshold', $event)" /></label>
          <button type="button" class="btn btn-secondary" @click="patch('semantic_rules', modelValue.semantic_rules.filter((_, n) => n !== index))">{{ label('remove') }}</button>
        </div>
        <button type="button" class="btn btn-secondary" :disabled="modelValue.semantic_rules.length >= 16" @click="patch('semantic_rules', [...modelValue.semantic_rules, { id: '', instruction: '', threshold: 0.8 }])">{{ label('add') }}</button>
      </div>
      <p class="text-xs text-gray-500">{{ label('metadata') }}</p>
    </div>
  </section>
</template>
