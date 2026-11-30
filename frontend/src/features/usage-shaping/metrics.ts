import type { UsageShapingMetrics } from '@/api/admin/usage'

export const emptyMetrics = (): UsageShapingMetrics => ({ zero_output_free_requests: 0, cost_comparable_requests: 0, requests: 0, comparable_requests: 0, before_tokens: 0, after_tokens: 0, before_cost: 0, after_cost: 0, before_cache_hit_requests: 0, after_cache_hit_requests: 0, before_cache_read_tokens: 0, after_cache_read_tokens: 0, before_input_tokens: 0, after_input_tokens: 0 })
export const metricKeys = ['zero_output_free_requests', 'cost_comparable_requests', 'requests', 'comparable_requests', 'before_tokens', 'after_tokens', 'before_cost', 'after_cost', 'before_cache_hit_requests', 'after_cache_hit_requests', 'before_cache_read_tokens', 'after_cache_read_tokens', 'before_input_tokens', 'after_input_tokens'] as const
export function sumMetrics(rows: UsageShapingMetrics[]): UsageShapingMetrics {
  const sum = emptyMetrics()
  for (const row of rows) for (const key of metricKeys) sum[key] = (sum[key] ?? 0) + (row[key] ?? 0)
  return sum
}
export function changePercent(before: number, after: number): number | null {
  if (before === 0) return after === 0 ? 0 : null
  return (after - before) / before * 100
}
export const entityKey = (id: number | null): string => id == null ? 'ungrouped' : String(id)

export function ratioPercent(numerator: number, denominator: number): number | null {
  return denominator > 0 ? numerator / denominator * 100 : null
}
