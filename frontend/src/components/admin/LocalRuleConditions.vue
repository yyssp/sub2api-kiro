<template>
  <div class="space-y-2">
    <div v-for="(condition, index) in modelValue" :key="index" class="flex flex-wrap items-center gap-2">
      <select :value="condition.type" class="input w-36" :aria-label="t('admin.riskControl.localRules.matchType')" :disabled="disabled" @change="update(index, 'type', ($event.target as HTMLSelectElement).value)">
        <option v-for="kind in kinds" :key="kind" :value="kind">{{ t(`admin.riskControl.localRules.types.${kind}`) }}</option>
      </select>
      <input :value="condition.value" class="input min-w-48 flex-1 font-mono" :aria-label="t('admin.riskControl.localRules.expression')" :placeholder="t('admin.riskControl.localRules.expression')" :disabled="disabled" @input="update(index, 'value', ($event.target as HTMLInputElement).value)" />
      <label class="inline-flex items-center gap-1 text-xs text-gray-500">
        <input type="checkbox" :checked="condition.case_sensitive" :disabled="disabled" @change="update(index, 'case_sensitive', ($event.target as HTMLInputElement).checked)" />
        {{ t('admin.riskControl.localRules.caseSensitive') }}
      </label>
      <button type="button" class="btn btn-secondary px-2" :aria-label="t('common.delete')" :disabled="disabled" @click="$emit('update:modelValue', modelValue.filter((_, i) => i !== index))">{{ t('common.delete') }}</button>
    </div>
    <button v-if="!single" type="button" class="text-sm font-medium text-primary-600 hover:text-primary-700 disabled:opacity-50" :disabled="disabled || modelValue.length >= 16" @click="$emit('update:modelValue', [...modelValue, { type: 'contains', value: '', case_sensitive: false }])">{{ t('admin.riskControl.localRules.addCondition') }}</button>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { LocalTextCondition } from '@/api/admin/riskControl'

const props = defineProps<{ modelValue: LocalTextCondition[]; disabled?: boolean; single?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: LocalTextCondition[]] }>()
const { t } = useI18n()
const kinds: LocalTextCondition['type'][] = ['contains', 'word', 'exact', 'regex']
function update(index: number, field: keyof LocalTextCondition, value: string | boolean) {
  emit('update:modelValue', props.modelValue.map((item, i) => i === index ? { ...item, [field]: value } as LocalTextCondition : item))
}
</script>
