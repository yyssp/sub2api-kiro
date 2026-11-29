<script setup lang="ts">
import { computed, ref } from 'vue'
import type { CacheStrategyConfig } from '@/api/admin/cacheStrategies'
import Select from '@/components/common/Select.vue'
import CacheConfigModule from '@/components/admin/CacheConfigModule.vue'
import CacheShapingFields from '@/components/admin/CacheShapingFields.vue'
import GeminiCacheStrategyFields from '@/components/admin/GeminiCacheStrategyFields.vue'
import CacheUsageLimitsFields from '@/components/admin/CacheUsageLimitsFields.vue'
import UsageMultiplierFields from '@/components/admin/UsageMultiplierFields.vue'
import { completeCacheStrategyConfig } from '@/views/admin/cacheStrategyEditor'
import defaults from '@/views/admin/cacheStrategyDefaults.json'
import migrated from '../../../backend/internal/service/testdata/cache_simplification_configs.json'

const cases = [...migrated, ...Object.entries(defaults).map(([id,config])=>({id:`default-${id}`,config}))]
const selection=ref('migrated-17')
const initial = () => completeCacheStrategyConfig(cases.find(x=>x.id===selection.value)!.config as CacheStrategyConfig)
const config=ref(initial())
const snapshot=ref(JSON.stringify(config.value))
const dirty=computed(()=>JSON.stringify(config.value)!==snapshot.value)
const options=cases.map(x=>({value:x.id,label:`${x.id} · ${x.config.protocol} · ${x.config.kind}`}))
function choose(value: string | number | boolean | null | undefined) {
 if(typeof value!=='string') return
 selection.value=value;config.value=initial();snapshot.value=JSON.stringify(config.value)
}
const saved=ref('')
function serialize() {saved.value=JSON.stringify(completeCacheStrategyConfig(config.value),null,2)}
</script>

<template>
  <main class="min-h-screen bg-gray-50 px-4 py-8 text-gray-900 dark:bg-dark-950 dark:text-white">
    <div class="mx-auto max-w-5xl space-y-6">
      <header class="space-y-3"><p class="text-sm font-medium text-primary-600">独立 worktree · 配置精简验证</p><h1 class="text-2xl font-bold">配置按阶段组织，细粒度控制完整保留</h1><p class="text-sm leading-6 text-gray-500">35 套迁入配置 + 14 套系统默认值。此页只编辑内存中的匿名样本，保存结果用于对照验证。</p></header>
      <CacheConfigModule title="验证样本">
        <Select :model-value="selection" :options="options" aria-label="验证样本" @update:model-value="choose" />
        <div class="flex flex-wrap items-center gap-3"><span class="rounded-full bg-primary-50 px-3 py-1 text-sm text-primary-700">{{ config.protocol }}</span><span class="text-sm">{{ config.kind }}</span><span class="text-sm" :class="dirty ? 'text-amber-600' : 'text-green-600'">{{ dirty ? '已修改样本' : '与载入配置一致' }}</span><button class="btn btn-secondary ml-auto" @click="choose(selection)">恢复样本</button><button class="btn btn-primary" @click="serialize">检查保存结果</button></div>
      </CacheConfigModule>
      <CacheConfigModule title="配置关联与执行顺序" hint="不同阶段的上限不能直接取最小值后合并。采样、补差、状态写入与最终截断先后不同，可能改变 token、费用和下一次命中。"><p class="text-sm leading-7 text-primary-700">资格与内容 → 前缀状态 → 候选用量 → 采样 / Plus → 最终边界 → 协议输出</p></CacheConfigModule>
      <CacheUsageLimitsFields v-model="config" />
      <UsageMultiplierFields v-if="config.kind==='usage_multiplier'" v-model="config" />
      <GeminiCacheStrategyFields v-else-if="config.protocol==='gemini'" v-model="config" />
      <CacheShapingFields v-else v-model="config" />
      <details v-if="saved" open class="rounded-xl bg-white p-4"><summary class="cursor-pointer font-semibold">当前表单保存结果</summary><pre class="mt-4 max-h-96 overflow-auto text-xs" data-saved-config>{{ saved }}</pre></details>
    </div>
  </main>
</template>
