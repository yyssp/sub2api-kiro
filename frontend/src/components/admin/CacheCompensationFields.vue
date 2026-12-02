<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CacheStrategyConfig } from '@/api/admin/cacheStrategies'
import CacheConfigModule from './CacheConfigModule.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
withDefaults(defineProps<{ section?: 'all' | 'compensation' | 'stream' }>(), { section: 'all' })
const config = defineModel<CacheStrategyConfig>({ required: true })
const { t } = useI18n()
const text = (key: string) => t(`admin.cacheStrategies.compensation.${key}`)
const enabled = computed({get: () => config.value.compensation?.enabled ?? false, set: (value: boolean) => {
 config.value.compensation = { apply_to: 'all', cache_read_multiplier: 1, cache_creation_multiplier: 1, output_threshold_tokens: 2000, output_multiplier: 1, cost_floor_enabled: false, cost_floor_margin_percent: 0, ...config.value.compensation, enabled: value }
}})
const retry = computed({get: () => config.value.stream?.pre_output_retry_enabled ?? true, set: (value: boolean) => {config.value.stream = {...config.value.stream, pre_output_retry_enabled: value}}})
const timeout = computed({get: () => config.value.stream?.first_output_timeout_seconds ?? 120, set: (value: number) => {config.value.stream = {...config.value.stream, first_output_timeout_seconds: Number(value)}}})
const targets = computed(() => ['all', 'stream', 'non_stream'].map(value => ({value, label: text(value)})))
</script>
<template>
 <CacheConfigModule v-if="section !== 'stream'" :title="section === 'all' ? text('title') : ''" :hint="text('hint')">
  <div class="flex items-center justify-between gap-4"><label class="input-label mb-0">{{ text('enabled') }}</label><Toggle v-model="enabled" /></div>
  <div v-if="enabled && config.compensation" class="space-y-5">
   <label class="block"><span class="input-label">{{ text('applyTo') }}</span><Select v-model="config.compensation.apply_to" :options="targets" /></label>
   <div class="border-t border-gray-100 pt-4 dark:border-dark-800">
    <p class="mb-3 text-sm font-medium">{{ text('cache') }}</p>
    <div class="grid gap-4 sm:grid-cols-2">
     <label><span class="input-label">{{ text('read') }}</span><input v-model.number="config.compensation.cache_read_multiplier" type="number" min="0" max="3" step="0.01" class="input" /></label>
     <label v-if="config.protocol !== 'gemini'"><span class="input-label">{{ text('write') }}</span><input v-model.number="config.compensation.cache_creation_multiplier" type="number" min="0" max="3" step="0.01" class="input" /></label>
    </div>
   </div>
   <div class="border-t border-gray-100 pt-4 dark:border-dark-800">
    <p class="mb-3 text-sm font-medium">{{ text('output') }}</p>
    <div class="grid gap-4 sm:grid-cols-2">
     <label><span class="input-label">{{ text('threshold') }}</span><input v-model.number="config.compensation.output_threshold_tokens" type="number" min="0" max="4000000" class="input" /></label>
     <label><span class="input-label">{{ text('multiplier') }}</span><input v-model.number="config.compensation.output_multiplier" type="number" min="0" max="3" step="0.01" class="input" /></label>
    </div>
   </div>
   <div class="space-y-3 border-t border-gray-100 pt-4 dark:border-dark-800">
    <div class="flex items-center justify-between gap-4"><span class="input-label mb-0">{{ text('floor') }}</span><Toggle v-model="config.compensation.cost_floor_enabled" /></div>
    <p class="text-xs leading-5 text-gray-500">{{ text('floorHint') }}</p>
    <label v-if="config.compensation.cost_floor_enabled" class="block"><span class="input-label">{{ text('margin') }}</span><input v-model.number="config.compensation.cost_floor_margin_percent" type="number" min="0" max="200" step="0.1" class="input" /></label>
   </div>
  </div>
 </CacheConfigModule>
 <CacheConfigModule v-if="section !== 'compensation' && config.protocol !== 'gemini'" :title="text('streamTitle')" :hint="text('streamHint')">
  <div class="flex items-center justify-between gap-4"><span class="input-label mb-0">{{ text('retry') }}</span><Toggle v-model="retry" /></div>
  <label class="block"><span class="input-label">{{ text('timeout') }}</span><input v-model.number="timeout" type="number" min="0" max="1800" class="input" /></label>
 </CacheConfigModule>
</template>
