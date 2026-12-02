<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { CacheStrategyConfig } from '@/api/admin/cacheStrategies'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import { computed } from 'vue'

const config = defineModel<CacheStrategyConfig>({ required: true })
const { t } = useI18n()
const text = (key: string) => t(`admin.cacheStrategies.form.${key}`)
const fields = [
  { key: 'input', label: 'usageInput', hint: 'usageInputHint' },
  { key: 'output', label: 'usageOutput', hint: 'usageOutputHint' },
  { key: 'cache_read', label: 'usageCacheRead', hint: 'usageCacheReadHint' },
  { key: 'cache_creation', label: 'usageCacheCreation', hint: 'usageCacheCreationHint' },
] as const
const modes = computed(() => ([
  ['raw', 'raw'], ['preserve', 'preserve'], ['sample_max', 'sampleMax'], ['sample_target', 'sampleTarget'],
] as const).map(([value, key]) => ({ value, label: t(`admin.cacheStrategies.usageModes.${key}`) })))
const caps = computed(() => [
  { key: 'output', max: 'final_output_max_tokens', min: 'final_output_jitter_min_tokens', jitterMax: 'final_output_jitter_max_tokens', label: 'finalOutputMaxTokens' },
  { key: 'cache_read', max: 'final_cache_read_max_tokens', min: 'final_cache_read_jitter_min_tokens', jitterMax: 'final_cache_read_jitter_max_tokens', label: 'finalCacheReadMaxTokens' },
  { key: 'cache_creation', max: 'final_cache_creation_max_tokens', min: 'final_cache_creation_jitter_min_tokens', jitterMax: 'final_cache_creation_jitter_max_tokens', label: 'finalCacheCreationMaxTokens' },
] as const)
</script>

<template>
  <section class="space-y-4 border-b border-gray-100 pb-5 dark:border-dark-800">
    <div class="flex items-start justify-between gap-4">
      <div><h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ text('usagePolicy') }}</h3><p class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400">{{ text('usagePolicyHint') }}</p></div>
      <Toggle v-model="config.usage.enabled" :aria-label="text('usagePolicy')" />
    </div>
    <div v-if="config.usage.enabled" class="divide-y divide-gray-100 dark:divide-dark-800">
      <div v-for="field in fields" :key="field.key" class="grid gap-4 py-4 md:grid-cols-[minmax(9rem,1fr)_minmax(0,2fr)]">
        <div><h4 class="text-sm font-medium text-gray-900 dark:text-white">{{ text(field.label) }}</h4><p class="mt-1 text-xs leading-5 text-gray-500 dark:text-dark-400">{{ text(field.hint) }}</p></div>
        <div class="space-y-3">
          <div class="grid items-start gap-3 sm:grid-cols-2">
            <label><span class="input-label">{{ text('usageMode') }}</span><Select v-model="config.usage[field.key].mode" :options="modes" :aria-label="text(field.label)" /></label>
            <label v-if="config.usage[field.key].mode === 'sample_max'"><span class="input-label">{{ text('usageMaxTokens') }}</span><input v-model.number="config.usage[field.key].max_tokens" type="number" min="1" class="input" /></label>
            <template v-if="config.usage[field.key].mode === 'sample_target'">
              <label><span class="input-label">{{ text('usageTargetTokens') }}</span><input v-model.number="config.usage[field.key].target_tokens" type="number" min="1" class="input" /></label>
              <label><span class="input-label">{{ text('usageNormalMaxMultiplier') }}</span><input v-model.number="config.usage[field.key].normal_max_multiplier" type="number" min="1" step="0.01" class="input" /></label>
            </template>
          </div>
          <label v-if="field.key === 'input'" class="flex items-center justify-between gap-3 text-sm"><span>{{ text('moveInputDelta') }}</span><Toggle v-model="config.usage.input.move_delta_to_cache_read" /></label>
          <template v-if="field.key === 'output'">
            <label class="flex items-center gap-2 text-sm"><input v-model="config.usage.final_output_guard_enabled" type="checkbox" class="checkbox" />{{ text('finalOutputGuardEnabled') }}</label>
            <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ text('finalOutputGuardEnabledHint') }}</p>
            <label class="flex items-center gap-2 text-sm"><input v-model="config.usage.output_uplift_enabled" :disabled="!config.usage.final_output_guard_enabled" type="checkbox" class="checkbox" />{{ text('outputUpliftEnabled') }}</label>
            <div class="grid gap-3 sm:grid-cols-2">
              <label><span class="input-label">{{ text('outputUpliftMinTokens') }}</span><input v-model.number="config.usage.output_uplift_min_tokens" :disabled="!config.usage.output_uplift_enabled || !config.usage.final_output_guard_enabled" type="number" min="0" class="input" /></label>
              <label><span class="input-label">{{ text('outputUpliftPercent') }}</span><input v-model.number="config.usage.output_uplift_percent" :disabled="!config.usage.output_uplift_enabled || !config.usage.final_output_guard_enabled" type="number" min="0" max="200" class="input" /></label>
            </div>
          </template>
          <template v-for="cap in caps" :key="cap.key">
            <template v-if="field.key === cap.key">
              <label class="block"><span class="input-label">{{ text(cap.label) }}</span><input v-model.number="config.usage[cap.max]" :disabled="cap.key === 'output' && !config.usage.final_output_guard_enabled" type="number" min="0" class="input" /></label>
              <details class="space-y-3">
                <summary class="cursor-pointer text-xs font-medium text-gray-600 dark:text-gray-300">{{ text('capVariation') }}</summary>
                <div class="grid gap-3 sm:grid-cols-2">
                  <label><span class="input-label">{{ text('finalOutputJitterMinTokens') }}</span><input v-model.number="config.usage[cap.min]" type="number" min="0" class="input" /></label>
                  <label><span class="input-label">{{ text('finalOutputJitterMaxTokens') }}</span><input v-model.number="config.usage[cap.jitterMax]" type="number" min="0" class="input" /></label>
                </div>
                <p class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ text('finalCapJitterHint') }}</p>
                <p class="text-xs leading-5 text-amber-600 dark:text-amber-400">{{ text('finalCapJitterValidationHint') }}</p>
              </details>
            </template>
          </template>
        </div>
      </div>
    </div>
  </section>
</template>
