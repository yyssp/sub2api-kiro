<template>
  <AppLayout>
    <div class="min-w-0 space-y-5">
      <div class="card flex flex-wrap items-center gap-3 p-4">
        <div class="flex rounded-lg bg-gray-100 p-1 dark:bg-dark-800" role="group" :aria-label="t('admin.usageShaping.breakdown')">
          <button v-for="value in dimensions" :key="value" type="button" class="rounded-md px-4 py-2 text-sm" :aria-pressed="dimension === value" :class="dimension === value ? 'bg-white font-medium shadow-sm dark:bg-dark-600' : 'text-gray-500'" @click="dimension = value">{{ t(`admin.usageShaping.${value}`) }}</button>
        </div>
        <DateRangePicker v-model:start-date="startDate" v-model:end-date="endDate" @change="load" />
        <Select v-model="selected" :options="entityOptions" class="w-full sm:w-52" :aria-label="t(`admin.usageShaping.${dimension}`)" />
        <button v-if="selected" type="button" class="btn btn-ghost" @click="selected = ''">{{ t('admin.usageShaping.clear') }}</button>
        <input v-model="search" type="search" class="input w-full sm:ml-auto sm:w-60" :placeholder="t('admin.usageShaping.search')" />
        <button type="button" class="btn btn-secondary" :disabled="loading" @click="load">{{ t('admin.usageShaping.refresh') }}</button>
      </div>
      <div v-if="error" role="alert" class="rounded-lg bg-red-50 p-4 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300">{{ error }}</div>
      <div class="grid gap-3 sm:grid-cols-2 xl:grid-cols-5" :aria-busy="loading">
        <div class="card p-4">
          <p class="text-xs text-gray-500" :title="t('admin.usageShaping.requestsHelp')">{{ t('admin.usageShaping.requests') }}</p>
          <p class="mt-3 text-2xl font-semibold tabular-nums">{{ loading ? '—' : totals.requests.toLocaleString() }}</p>
          <p class="mt-2 text-xs text-gray-500">{{ t('admin.usageShaping.comparable') }} {{ totals.comparable_requests.toLocaleString() }} · {{ coverage }}%<br />{{ t('admin.usageShaping.costComparable') }} {{ totals.cost_comparable_requests.toLocaleString() }}<br />{{ t('admin.usageShaping.zeroOutputFree') }} {{ (totals.zero_output_free_requests ?? 0).toLocaleString() }}</p>
        </div>
        <div v-for="stage in ['before', 'after'] as const" :key="stage" class="card p-4">
          <p class="text-xs text-gray-500">{{ t(`admin.usageShaping.${stage}Cost`) }} · USD</p>
          <p class="mt-3 text-2xl font-semibold tabular-nums">{{ hasCostComparable && !loading ? money(stage === 'before' ? totals.before_cost : totals.after_cost) : '—' }}</p>
          <p class="mt-2 text-xs text-gray-500">{{ t('admin.usageShaping.costComparable') }} {{ totals.cost_comparable_requests.toLocaleString() }}</p>
        </div>
        <div class="card p-4">
          <p class="text-xs text-gray-500">{{ t('admin.usageShaping.costDelta') }}</p>
          <p class="mt-3 text-2xl font-semibold tabular-nums" :class="tone(totals.after_cost - totals.before_cost)">{{ hasCostComparable && !loading ? signedMoney(totals.after_cost - totals.before_cost) : '—' }}</p>
          <p class="mt-2 text-xs text-gray-500"><span class="font-medium" :class="tone(hasCostComparable ? changePercent(totals.before_cost, totals.after_cost) : null)">{{ hasCostComparable ? percent(totals.before_cost, totals.after_cost) : '—' }}</span> · {{ t('admin.usageShaping.percent') }}</p>
        </div>
        <div class="card p-4 sm:col-span-2 xl:col-span-1">
          <p class="text-xs text-gray-500">{{ t('admin.usageShaping.tokenComparison') }}</p>
          <p class="mt-3 text-xl font-semibold tabular-nums">{{ hasComparable && !loading ? `${compact(totals.before_tokens)} → ${compact(totals.after_tokens)}` : '—' }}</p>
          <p class="mt-2 text-xs font-medium" :class="tone(hasComparable ? totals.after_tokens - totals.before_tokens : null)">{{ hasComparable ? `${signedTokens(totals.after_tokens - totals.before_tokens)} · ${percent(totals.before_tokens, totals.after_tokens)}` : '—' }}</p>
        </div>
      </div>
      <div class="card p-4" data-test="cache-comparison" :title="t('admin.usageShaping.cacheHitHelp')">
        <p class="text-xs text-gray-500">{{ t('admin.usageShaping.cache_hit_rate') }} · {{ t('admin.usageShaping.beforeAfter') }}</p>
        <div class="mt-3 flex flex-wrap items-baseline gap-x-6 gap-y-2 tabular-nums" data-test="cache-hit-rate">
          <p class="text-2xl font-semibold">{{ hasComparable && !loading ? `${cacheRate(totals, 'before')} → ${cacheRate(totals, 'after')}` : '—' }}</p>
          <p class="text-sm font-medium" :class="tone(totals.after_cache_hit_requests - totals.before_cache_hit_requests)">{{ hasComparable ? `${percentagePoints(totals, 'cache_hit_rate')} · ${percent(totals.before_cache_hit_requests, totals.after_cache_hit_requests)}` : '—' }}</p>
        </div>
      </div>
      <div class="grid min-w-0 grid-cols-1 gap-4 xl:grid-cols-5">
        <section class="card min-w-0 p-4 xl:col-span-3">
          <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
            <h2 class="text-sm font-semibold">{{ t('admin.usageShaping.trend') }}</h2>
            <div class="flex flex-wrap gap-1">
              <button v-for="value in metrics" :key="value" type="button" class="rounded-md px-3 py-1.5 text-xs" :aria-pressed="metric === value" :class="metric === value ? 'bg-primary-50 text-primary-600 dark:bg-primary-900/20' : 'text-gray-500'" @click="metric = value">{{ t(`admin.usageShaping.${value}`) }}</button>
            </div>
            <Select v-model="granularity" :options="granularityOptions" class="w-28" size="sm" :aria-label="t('admin.usageShaping.trend')" @change="load" />
          </div>
          <div v-if="loading" class="flex h-72 items-center justify-center"><LoadingSpinner /></div>
          <div v-else-if="totals.requests" class="relative h-72 min-w-0"><Bar v-if="metric === 'requests'" :data="trendRequestData" :options="requestOptions" /><Line v-else :data="trendData" :options="trendOptions" /></div>
          <p v-else class="flex h-72 items-center justify-center text-sm text-gray-400">{{ t('admin.usageShaping.empty') }}</p>
        </section>
        <section class="card min-w-0 p-4 xl:col-span-2">
          <div class="mb-2 flex flex-wrap items-center justify-between gap-3"><h2 class="text-sm font-semibold">{{ t(`admin.usageShaping.${dimension}`) }} · Top 8</h2>
            <Select v-model="rankMetric" :options="rankMetricOptions" class="w-40" size="sm" :aria-label="t('admin.usageShaping.ranking')" />
          </div>
          <p class="mb-3 text-xs text-gray-500">{{ t('admin.usageShaping.topHint') }}</p>
          <div v-if="loading" class="flex h-72 items-center justify-center"><LoadingSpinner /></div>
          <div v-else-if="rankRows.length" class="relative h-72 min-w-0"><Bar :data="rankData" :options="rankOptions" /></div>
          <p v-else class="flex h-72 items-center justify-center text-sm text-gray-400">{{ t('admin.usageShaping.noComparable') }}</p>
        </section>
      </div>
      <section class="card min-w-0 overflow-hidden">
        <div class="flex flex-wrap items-center justify-between gap-3 p-4"><h2 class="text-sm font-semibold">{{ t(`admin.usageShaping.${dimension}`) }} · {{ t('admin.usageShaping.breakdown') }}</h2><div class="flex gap-2"><Select v-model="sort" :options="sortOptions" class="w-44" size="sm" :aria-label="t('admin.usageShaping.sort')" /><button type="button" class="btn btn-secondary" :disabled="!filteredRows.length" @click="exportAggregates">{{ t('admin.usageShaping.export') }}</button></div></div>
        <div class="overflow-x-auto"><table class="w-full whitespace-nowrap text-right text-sm tabular-nums">
          <thead class="bg-gray-50 text-xs text-gray-500 dark:bg-dark-800"><tr>
            <th class="px-4 py-3 text-left">{{ t(`admin.usageShaping.${dimension}`) }}</th>
            <th v-for="key in ['requests', 'beforeCost', 'afterCost', 'costDelta', 'percent', 'tokenComparison', 'beforeCacheHitRate', 'afterCacheHitRate', 'cacheHitRateDelta']" :key="key" class="px-4 py-3">{{ t(`admin.usageShaping.${key}`) }}</th>
          </tr></thead>
          <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
            <tr v-for="row in paginatedRows" :key="entityKey(row.id)">
              <td class="max-w-72 truncate px-4 py-4 text-left" :title="entityName(row)">{{ entityName(row) }} <span v-if="row.id != null" class="text-xs text-gray-400">#{{ row.id }}</span></td>
              <td class="px-4 py-4" :title="sampleCoverage(row)">{{ row.requests.toLocaleString() }}</td>
              <td class="px-4 py-4" :title="row.before_cost.toFixed(8)">{{ row.cost_comparable_requests ? money(row.before_cost) : '—' }}</td>
              <td class="px-4 py-4" :title="row.after_cost.toFixed(8)">{{ row.cost_comparable_requests ? money(row.after_cost) : '—' }}</td>
              <td class="px-4 py-4" :class="tone(row.after_cost-row.before_cost)">{{ row.cost_comparable_requests ? signedMoney(row.after_cost-row.before_cost) : '—' }}</td>
              <td class="px-4 py-4 font-medium" :class="tone(row.cost_comparable_requests ? changePercent(row.before_cost,row.after_cost) : null)">{{ row.cost_comparable_requests ? percent(row.before_cost,row.after_cost) : '—' }}</td>
              <td class="px-4 py-4"><template v-if="row.comparable_requests"><div>{{ compact(row.before_tokens) }} → {{ compact(row.after_tokens) }}</div><div class="mt-1 text-xs" :class="tone(row.after_tokens-row.before_tokens)">{{ signedTokens(row.after_tokens-row.before_tokens) }} · {{ percent(row.before_tokens,row.after_tokens) }}</div></template><span v-else>—</span></td>
              <td class="px-4 py-4" data-test="before-hit-rate">{{ cacheRate(row,'before') }}</td><td class="px-4 py-4" data-test="after-hit-rate">{{ cacheRate(row,'after') }}</td>
              <td class="px-4 py-4 font-medium" :class="tone(row.after_cache_hit_requests-row.before_cache_hit_requests)"><template v-if="row.comparable_requests"><div>{{ percentagePoints(row,'cache_hit_rate') }}</div><div class="mt-1 text-xs">{{ percent(row.before_cache_hit_requests,row.after_cache_hit_requests) }}</div></template><span v-else>—</span></td>
            </tr>
            <tr v-if="!paginatedRows.length"><td colspan="10" class="p-10 text-center text-gray-400">{{ loading ? t('common.loading') : t('admin.usageShaping.empty') }}</td></tr>
          </tbody>
          <tfoot v-if="filteredRows.length" class="border-t border-gray-200 bg-gray-50 font-medium dark:border-dark-700 dark:bg-dark-800"><tr>
            <td class="px-4 py-4 text-left">{{ t('admin.usageShaping.summary') }}</td><td class="px-4 py-4" :title="sampleCoverage(totals)">{{ totals.requests.toLocaleString() }}</td>
            <td class="px-4 py-4">{{ hasCostComparable ? money(totals.before_cost) : '—' }}</td><td class="px-4 py-4">{{ hasCostComparable ? money(totals.after_cost) : '—' }}</td>
            <td class="px-4 py-4" :class="tone(totals.after_cost-totals.before_cost)">{{ hasCostComparable ? signedMoney(totals.after_cost-totals.before_cost) : '—' }}</td>
            <td class="px-4 py-4" :class="tone(hasCostComparable ? changePercent(totals.before_cost,totals.after_cost) : null)">{{ hasCostComparable ? percent(totals.before_cost,totals.after_cost) : '—' }}</td>
            <td class="px-4 py-4">{{ hasComparable ? `${compact(totals.before_tokens)} → ${compact(totals.after_tokens)}` : '—' }}<div v-if="hasComparable" class="mt-1 text-xs" :class="tone(totals.after_tokens-totals.before_tokens)">{{ signedTokens(totals.after_tokens-totals.before_tokens) }} · {{ percent(totals.before_tokens,totals.after_tokens) }}</div></td>
            <td class="px-4 py-4">{{ cacheRate(totals,'before') }}</td><td class="px-4 py-4">{{ cacheRate(totals,'after') }}</td>
            <td class="px-4 py-4" :class="tone(totals.after_cache_hit_requests-totals.before_cache_hit_requests)"><template v-if="hasComparable"><div>{{ percentagePoints(totals,'cache_hit_rate') }}</div><div class="mt-1 text-xs">{{ percent(totals.before_cache_hit_requests,totals.after_cache_hit_requests) }}</div></template><span v-else>—</span></td>
          </tr></tfoot>
        </table></div>
        <Pagination v-if="filteredRows.length" :page="page" :page-size="pageSize" :total="filteredRows.length" @update:page="page = $event" @update:page-size="pageSize = $event; page = 1" />
      </section>
      <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('admin.usageShaping.coverage') }} {{ t('admin.usageShaping.pricingNote') }} {{ t('admin.usageShaping.allFiltered') }} {{ t('admin.usageShaping.cacheHitHelp') }}</p>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, CategoryScale, LinearScale, PointElement, LineElement, BarElement, Tooltip, Legend, type ChartOptions, type ChartEvent, type ActiveElement, type TooltipItem } from 'chart.js'
import { Line, Bar } from 'vue-chartjs'
import { useDark } from '@vueuse/core'
import AppLayout from '@/components/layout/AppLayout.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import Pagination from '@/components/common/Pagination.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import { getShapingStats, type UsageShapingStat, type UsageShapingStats, type UsageShapingPoint, type UsageShapingMetrics } from '@/api/admin/usage'
import { formatCompactNumber } from '@/utils/format'
import { sumMetrics, emptyMetrics, changePercent, entityKey, ratioPercent } from '@/features/usage-shaping/metrics'

ChartJS.register(CategoryScale, LinearScale, PointElement, LineElement, BarElement, Tooltip, Legend)
const { t, locale } = useI18n()
const isDark = useDark()
const dimensions = ['account', 'group'] as const
const metrics = ['cost', 'tokens', 'requests', 'cache_hit_rate'] as const
const dimension = ref<'account' | 'group'>('account')
const metric = ref<typeof metrics[number]>('cost')
const rankMetric = ref<'delta' | 'cost' | 'tokens' | 'requests' | 'cache_hit_rate'>('delta')
const granularity = ref<'auto' | 'hour' | 'day'>('auto')
const data = ref<UsageShapingStats | null>(null)
const selected = ref(''), search = ref(''), sort = ref('after')
const entityOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('admin.usageShaping.all') },
  ...(data.value?.breakdown ?? []).map(row => ({ value: entityKey(row.id), label: entityName(row) })),
])
const granularityOptions = computed<SelectOption[]>(() => [
  { value: 'auto', label: t('admin.usageShaping.auto') },
  { value: 'day', label: t('admin.usageShaping.day') },
  { value: 'hour', label: t('admin.usageShaping.hour') },
])
const rankMetricOptions = computed<SelectOption[]>(() => [
  { value: 'delta', label: t('admin.usageShaping.costDelta') },
  { value: 'cost', label: t('admin.usageShaping.compareCost') },
  { value: 'tokens', label: t('admin.usageShaping.compareTokens') },
  { value: 'cache_hit_rate', label: t('admin.usageShaping.cache_hit_rate') },
  { value: 'requests', label: t('admin.usageShaping.requests') },
])
const sortOptions = computed<SelectOption[]>(() => [
  { value: 'after', label: t('admin.usageShaping.sortAfter') },
  { value: 'delta', label: t('admin.usageShaping.sortDelta') },
  { value: 'tokens', label: t('admin.usageShaping.sortTokens') },
  { value: 'cache_hit_rate', label: t('admin.usageShaping.afterCacheHitRate') },
  { value: 'requests', label: t('admin.usageShaping.requests') },
])
const page = ref(1), pageSize = ref(20)
const dateString = (d: Date) => `${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`
const today = new Date(), week = new Date(today)
week.setDate(week.getDate()-6)
const startDate = ref(dateString(week)), endDate = ref(dateString(today))
const loading = ref(false), error = ref('')
let controller: AbortController | undefined
const entityName = (row: UsageShapingStat) => row.name || t(row.id == null ? 'admin.usageShaping.ungrouped' : 'admin.usageShaping.deleted')
const filteredRows = computed(() => {
  const query = search.value.trim().toLowerCase()
  return (data.value?.breakdown ?? []).filter(row => (!selected.value || entityKey(row.id) === selected.value) && (!query || entityName(row).toLowerCase().includes(query) || String(row.id ?? '').includes(query)))
})
const sortedRows = computed(() => [...filteredRows.value].sort((a,b) => sort.value === 'delta' ? Math.abs(b.after_cost-b.before_cost)-Math.abs(a.after_cost-a.before_cost) : sort.value === 'tokens' ? Math.abs(b.after_tokens-b.before_tokens)-Math.abs(a.after_tokens-a.before_tokens) : sort.value === 'requests' ? b.requests-a.requests : sort.value === 'cache_hit_rate' ? rankHitRate(b)-rankHitRate(a) : b.after_cost-a.after_cost))
const paginatedRows = computed(() => sortedRows.value.slice((page.value-1)*pageSize.value,page.value*pageSize.value))
const totals = computed(() => sumMetrics(filteredRows.value))
const hasComparable = computed(() => totals.value.comparable_requests > 0)
const hasCostComparable = computed(() => totals.value.cost_comparable_requests > 0)
const sampleCoverage = (row: UsageShapingMetrics) => t('admin.usageShaping.samples', {token: row.comparable_requests, cost: row.cost_comparable_requests, total: row.requests}) + ` · ${t('admin.usageShaping.zeroOutputFree')}: ${row.zero_output_free_requests ?? 0}`
const coverage = computed(() => totals.value.requests ? (totals.value.comparable_requests/totals.value.requests*100).toFixed(1) : '0.0')
const money = (n: number) => '$'+n.toLocaleString('en-US',{minimumFractionDigits:4,maximumFractionDigits:4})
const compact = (n: number) => formatCompactNumber(n)
const signedMoney = (n: number) => `${n > 0 ? '+' : n < 0 ? '−' : ''}${money(Math.abs(n))}`
const signedTokens = (n: number) => `${n > 0 ? '+' : n < 0 ? '−' : ''}${compact(Math.abs(n))}`
const percent = (before: number, after: number) => { const value = changePercent(before,after); return value == null ? '—' : `${value>0?'+':''}${value.toFixed(1)}%` }
type ComparisonMetric = Exclude<typeof metrics[number], 'requests'>
function metricValue(row: UsageShapingMetrics, stage: 'before' | 'after', kind: ComparisonMetric): number | null {
  if (!(kind === 'cost' ? row.cost_comparable_requests : row.comparable_requests)) return null
  if (kind === 'cache_hit_rate') return ratioPercent(row[`${stage}_cache_hit_requests`], row.comparable_requests)
  return kind === 'cost' ? row[`${stage}_cost`] : row[`${stage}_tokens`]
}
const rateText = (n: number | null) => n == null ? '—' : `${n.toFixed(1)}%`
const cacheRate = (row: UsageShapingMetrics, stage: 'before' | 'after') => rateText(metricValue(row, stage, 'cache_hit_rate'))
function percentagePoints(row: UsageShapingMetrics, kind: 'cache_hit_rate'): string {
 const before = metricValue(row, 'before', kind), after = metricValue(row, 'after', kind)
 if (before == null || after == null) return '—'
 const delta = after - before
 return `${delta > 0 ? '+' : ''}${delta.toFixed(1)} ${t('admin.usageShaping.percentagePoints')}`
}
const comparisonMetric = computed<ComparisonMetric>(() => metric.value === 'requests' ? 'cost' : metric.value)
const formatMetric = (value: number | null, kind: ComparisonMetric) => value == null ? '—' : kind === 'cost' ? money(value) : kind === 'cache_hit_rate' ? rateText(value) : compact(value)
const direction = (n: number | null) => n != null && n > 1e-10 ? 'positive' : n != null && n < -1e-10 ? 'negative' : 'neutral'
const tone = (n: number | null) => ({positive:'text-emerald-600 dark:text-emerald-400',negative:'text-rose-600 dark:text-rose-400',neutral:'text-gray-500'})[direction(n)]
const points = computed(() => {
  const ids = new Set(filteredRows.value.map(r=>entityKey(r.id)))
  const buckets = new Map<string, UsageShapingPoint>()
  for (const bucket of data.value?.buckets ?? []) buckets.set(new Date(bucket).toISOString(),{...emptyMetrics(),id:null,bucket})
  for (const point of data.value?.series ?? []) {
    if (!ids.has(entityKey(point.id))) continue
    const key = new Date(point.bucket).toISOString()
    const target = buckets.get(key) ?? {...emptyMetrics(),id:null,bucket:point.bucket}
    Object.assign(target,sumMetrics([target,point])); buckets.set(key,target)
  }
  return [...buckets.values()].sort((a,b)=>Date.parse(a.bucket)-Date.parse(b.bucket))
})
const colors = computed(()=>({text:isDark.value?'#cbd5e1':'#64748b',grid:isDark.value?'#293548':'#edf0f5',before:'#94a3b8',after:isDark.value?'#a5b4fc':'#6366f1',positive:isDark.value?'#34d399':'#059669',negative:isDark.value?'#fb7185':'#e11d48',neutral:isDark.value?'#9ca3af':'#6b7280'}))
const labels = computed(()=>points.value.map(p=>new Date(p.bucket).toLocaleString(locale.value,{month:'2-digit',day:'2-digit',...(data.value?.granularity==='hour'?{hour:'2-digit',minute:'2-digit',hour12:false}:{} )})))
const trendData = computed(()=>({labels:labels.value,datasets:(['before','after'] as const).map(stage=>({label:t(`admin.usageShaping.${stage}`),data:points.value.map(p=>metricValue(p, stage, comparisonMetric.value)),borderColor:colors.value[stage],backgroundColor:colors.value[stage],borderDash:stage==='before'?[5,4]:[],borderWidth:2,pointRadius:points.value.length>40?0:2,tension:.2,spanGaps:false}))}))
const trendRequestData = computed(()=>({labels:labels.value,datasets:[{label:t('admin.usageShaping.requests'),data:points.value.map(p=>p.requests),backgroundColor:colors.value.after,borderRadius:3}]}))
function chartBase(horizontal = false) {
  return {responsive:true,maintainAspectRatio:false,animation:false as const,interaction:{intersect:false,mode:'index' as const},plugins:{legend:{labels:{color:colors.value.text,usePointStyle:true,font:{size:11}}}},scales:{x:{grid:{display:!horizontal,color:colors.value.grid},ticks:{color:colors.value.text,maxTicksLimit:7}},y:{beginAtZero:true,grid:{color:colors.value.grid},ticks:{color:colors.value.text}}}}
}
const trendOptions = computed<ChartOptions<'line'>>(() => ({
 ...chartBase(),
 plugins: {...chartBase().plugins, tooltip: {callbacks: {
  label: (ctx: TooltipItem<'line'>) => `${ctx.dataset.label}: ${formatMetric(ctx.raw == null ? null : Number(ctx.raw), comparisonMetric.value)}`,
  footer: (items: TooltipItem<'line'>[]) => {
   const point = points.value[items[0]?.dataIndex]
   if (!point || !(comparisonMetric.value === 'cost' ? point.cost_comparable_requests : point.comparable_requests)) return t('admin.usageShaping.noComparable')
   const kind = comparisonMetric.value, before = metricValue(point, 'before', kind)!, after = metricValue(point, 'after', kind)!
   const delta = kind === 'cache_hit_rate' ? percentagePoints(point, kind) : `${kind === 'cost' ? signedMoney(after-before) : signedTokens(after-before)} (${percent(before,after)})`
   return `${t('admin.usageShaping.delta')}: ${delta}\n${t('admin.usageShaping.comparable')}: ${point.comparable_requests.toLocaleString()}`
  },
 }}},
 scales: {...chartBase().scales, y: {...chartBase().scales.y, ...(metric.value === 'cache_hit_rate' ? {max: 100} : {}), ticks: {color: colors.value.text, callback: value => formatMetric(Number(value), comparisonMetric.value)}}},
}))
const requestOptions = computed<ChartOptions<'bar'>>(()=>({...chartBase(),scales:{...chartBase().scales,y:{...chartBase().scales.y,ticks:{color:colors.value.text,precision:0}}},plugins:{...chartBase().plugins,tooltip:{callbacks:{footer:(items:TooltipItem<'bar'>[])=>{const p=points.value[items[0]?.dataIndex];return p?`${t('admin.usageShaping.comparable')}: ${p.comparable_requests.toLocaleString()} / ${p.requests.toLocaleString()}`:''}}}}}))
const rankHitRate = (row: UsageShapingMetrics) => metricValue(row, 'after', 'cache_hit_rate') ?? -1
const rankRows = computed(()=>filteredRows.value.filter(r=>rankMetric.value==='requests'||(rankMetric.value==='cost'||rankMetric.value==='delta'?r.cost_comparable_requests>0:r.comparable_requests>0)).slice().sort((a,b)=>rankMetric.value==='delta'?Math.abs(b.after_cost-b.before_cost)-Math.abs(a.after_cost-a.before_cost):rankMetric.value==='requests'?b.requests-a.requests:rankMetric.value==='cache_hit_rate'?rankHitRate(b)-rankHitRate(a):rankMetric.value==='tokens'?b.after_tokens-a.after_tokens:b.after_cost-a.after_cost).slice(0,8))
const rankData = computed(()=>({labels:rankRows.value.map(entityName),datasets:rankMetric.value==='delta'?[{label:t('admin.usageShaping.costDelta'),data:rankRows.value.map(r=>r.after_cost-r.before_cost),backgroundColor:rankRows.value.map(r=>colors.value[direction(r.after_cost-r.before_cost)]),borderRadius:3}]:rankMetric.value==='requests'?[{label:t('admin.usageShaping.requests'),data:rankRows.value.map(r=>r.requests),backgroundColor:colors.value.after,borderRadius:3}]:(['before','after'] as const).map(stage=>({label:t(`admin.usageShaping.${stage}`),data:rankRows.value.map(r=>metricValue(r,stage,rankMetric.value==='cache_hit_rate'?'cache_hit_rate':rankMetric.value==='cost'?'cost':'tokens')),backgroundColor:colors.value[stage],borderRadius:3}))}))
function formatRankingValue(value: number): string {
 return rankMetric.value === 'cache_hit_rate' ? rateText(value) : rankMetric.value === 'tokens' ? compact(value) : rankMetric.value === 'requests' ? value.toLocaleString() : money(value)
}
const rankOptions = computed<ChartOptions<'bar'>>(()=>({...chartBase(true),indexAxis:'y',onClick:(_event:ChartEvent,elements:ActiveElement[])=>{const row=rankRows.value[elements[0]?.index];if(row)selected.value=entityKey(row.id)},scales:{x:{...chartBase(true).scales.x,beginAtZero:true,...(rankMetric.value==='cache_hit_rate'?{max:100}:{}),ticks:{color:colors.value.text,callback:value=>formatRankingValue(Number(value))}},y:{...chartBase(true).scales.y,grid:{display:false},ticks:{color:colors.value.text,callback:(_value,index)=>{const n=rankRows.value[index]?entityName(rankRows.value[index]):'';return n.length>18?n.slice(0,18)+'…':n}}}},plugins:{...chartBase().plugins,tooltip:{callbacks:{label:(ctx:TooltipItem<'bar'>)=>`${ctx.dataset.label}: ${formatRankingValue(Number(ctx.raw))}`,footer:()=>t('admin.usageShaping.rankHint')}}}}))
async function load() {
  controller?.abort();const current=new AbortController();controller=current;error.value='';loading.value=true;data.value=null;page.value=1
  const days = (Date.parse(`${endDate.value}T00:00:00Z`) - Date.parse(`${startDate.value}T00:00:00Z`)) / 86400000 + 1
  if(!Number.isFinite(days)||days<1||days>366||(granularity.value==='hour'&&days>31)){error.value=t('admin.usageShaping.rangeError');loading.value=false;return}
  try {const result=await getShapingStats({dimension:dimension.value,start_date:startDate.value,end_date:endDate.value,timezone:Intl.DateTimeFormat().resolvedOptions().timeZone,...(granularity.value==='auto'?{}:{granularity:granularity.value})},current.signal);if(!current.signal.aborted)data.value=result}
  catch {if(!current.signal.aborted)error.value=t('admin.usageShaping.failed')}
  finally{if(controller===current)loading.value=false}
}
function exportAggregates() {
  const headers = [t(`admin.usageShaping.${dimension.value}`), ...['requests','comparable','costComparable','beforeCost','afterCost','costDelta','percent','before','after','tokenDelta','tokenPercent','beforeCacheHitRate','afterCacheHitRate','cacheHitRateDelta','cacheHitRatePercent'].map(key=>t(`admin.usageShaping.${key}`))]
  const rows = sortedRows.value.map(r=>[entityName(r),r.requests,r.comparable_requests,r.cost_comparable_requests,
    ...(r.cost_comparable_requests?[r.before_cost.toFixed(10),r.after_cost.toFixed(10),(r.after_cost-r.before_cost).toFixed(10),percent(r.before_cost,r.after_cost)]:['','','','']),
    ...(r.comparable_requests?[r.before_tokens,r.after_tokens,r.after_tokens-r.before_tokens,percent(r.before_tokens,r.after_tokens),cacheRate(r,'before'),cacheRate(r,'after'),percentagePoints(r,'cache_hit_rate'),percent(r.before_cache_hit_requests,r.after_cache_hit_requests)]:['','','','','','','',''])])
  const csv='\uFEFF'+[headers,...rows].map(row=>row.map(v=>'"'+String(v).replace(/"/g,'""')+'"').join(',')).join('\r\n')
  const url=URL.createObjectURL(new Blob([csv],{type:'text/csv;charset=utf-8'}));const a=document.createElement('a');a.href=url;a.download=`usage-shaping-${dimension.value}-${startDate.value}-${endDate.value}.csv`;a.click();URL.revokeObjectURL(url)
}
watch(dimension,()=>{selected.value='';search.value='';void load()})
watch([selected,search,sort],()=>{page.value=1})
onMounted(load)
onUnmounted(()=>controller?.abort())
</script>
