import { describe, expect, it } from 'vitest'
import { changePercent, emptyMetrics, sumMetrics, ratioPercent } from '../metrics'

describe('shaping aggregates', () => {
  it('uses the ratio of totals instead of averaging entity percentages', () => {
    const total = sumMetrics([
      {...emptyMetrics(), requests: 20, comparable_requests: 10, before_cost: 100, after_cost: 200, before_tokens: 1000, after_tokens: 800},
      {...emptyMetrics(), requests: 10, comparable_requests: 10, before_cost: 900, after_cost: 900, before_tokens: 3000, after_tokens: 3200}
    ])
    expect(total).toEqual({...emptyMetrics(),cost_comparable_requests:0,requests:30,comparable_requests:20,before_cost:1000,after_cost:1100,before_tokens:4000,after_tokens:4000})
    expect(changePercent(total.before_cost,total.after_cost)).toBe(10)
    expect(changePercent(total.before_tokens,total.after_tokens)).toBe(0)
  })
  it('handles zero baselines and shrinkage', () => {
    expect(changePercent(0,0)).toBe(0)
    expect(changePercent(0,5)).toBeNull()
    expect(changePercent(100,50)).toBe(-50)
  })
})

it('computes hit and token share from weighted totals and leaves missing denominators unknown', () => {
 const total=sumMetrics([
  {...emptyMetrics(), comparable_requests:1,before_cache_hit_requests:1,after_cache_hit_requests:1,before_cache_read_tokens:10,after_cache_read_tokens:20,before_input_tokens:20,after_input_tokens:40},
  {...emptyMetrics(), comparable_requests:9,before_cache_hit_requests:0,after_cache_hit_requests:4,before_cache_read_tokens:0,after_cache_read_tokens:30,before_input_tokens:180,after_input_tokens:160},
 ])
 expect(ratioPercent(total.before_cache_hit_requests,total.comparable_requests)).toBe(10)
 expect(ratioPercent(total.after_cache_hit_requests,total.comparable_requests)).toBe(50)
 expect(ratioPercent(total.after_cache_read_tokens,total.after_input_tokens)).toBe(25)
 expect(ratioPercent(0,0)).toBeNull()
})
