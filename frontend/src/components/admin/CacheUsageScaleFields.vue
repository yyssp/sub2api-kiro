<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CacheStrategyConfig } from '@/api/admin/cacheStrategies'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'

const config = defineModel<CacheStrategyConfig>({ required: true })
const { t } = useI18n()
const text = (key: string) => t(`admin.cacheStrategies.scale.${key}`)
const fields = computed(() => config.value.protocol === 'gemini'
  ? ['input', 'output', 'cache_read'] as const
  : ['input', 'output', 'cache_read', 'cache_creation'] as const)
const conditions = computed(() => ['always', 'gt', 'gte', 'lt', 'lte', 'eq', 'neq', 'between'].map(value => ({ value, label: text(value) })))
</script>

<template>
  <section v-if="config.usage_scale" class="space-y-4 border-b border-gray-100 pb-5 dark:border-dark-800">
    <div class="flex items-center justify-between gap-4"><h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ text('title') }}</h3><Toggle v-model="config.usage.enabled" :aria-label="text('enabled')" /></div>
    <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ text('help') }}</p>
    <div class="divide-y divide-gray-100 dark:divide-dark-800">
      <div v-for="field in fields" :key="field" class="grid gap-4 py-4 md:grid-cols-[minmax(7rem,1fr)_minmax(0,3fr)]">
        <h4 class="pt-1 text-sm font-medium text-gray-900 dark:text-white">{{ text(field) }}</h4>
        <div class="grid gap-3 sm:grid-cols-2">
          <label><span class="input-label">{{ text('condition') }}</span><Select v-model="config.usage_scale[field].condition" :data-scale-condition="field" :options="conditions" :aria-label="`${text(field)} · ${text('condition')}`" /></label>
          <label v-if="config.usage_scale[field].condition !== 'always'"><span class="input-label">{{ text('threshold') }}</span><input v-model.number="config.usage_scale[field].threshold_tokens" :data-scale-threshold="field" type="number" required min="0" max="4000000" class="input" /></label>
          <label v-if="config.usage_scale[field].condition === 'between'"><span class="input-label">{{ text('upper') }}</span><input v-model.number="config.usage_scale[field].upper_tokens" :data-scale-upper="field" type="number" required :min="config.usage_scale[field].threshold_tokens" max="4000000" class="input" /></label>
          <label><span class="input-label">{{ text('multiplier') }}</span><input v-model.number="config.usage_scale[field].multiplier" :data-scale-multiplier="field" type="number" required min="0" max="1000" step="0.01" class="input" /></label>
          <label><span class="input-label">{{ text('max') }}</span><input v-model.number="config.usage_scale[field].max_tokens" :data-scale-max="field" type="number" required min="0" max="4000000" class="input" /></label>
        </div>
      </div>
    </div>
    <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ config.protocol === 'gemini' ? text('gemini') : text('ttl') }}</p>
  </section>
</template>
