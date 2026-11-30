import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import Select from '@/components/common/Select.vue'

const mocks = vi.hoisted(() => ({ getShapingStats: vi.fn() }))
vi.mock('@/api/admin/usage', () => mocks)
vi.mock('vue-i18n', async (importOriginal) => ({ ...await importOriginal<typeof import('vue-i18n')>(), useI18n: () => ({ t: (key: string) => key, locale: ref('zh-CN') }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: defineComponent({ template: '<main><slot /></main>' }) }))
vi.mock('@/components/common/DateRangePicker.vue', () => ({ default: defineComponent({ template: '<div />' }) }))
vi.mock('@/components/common/Pagination.vue', () => ({ default: defineComponent({ template: '<div />' }) }))
vi.mock('@/components/common/LoadingSpinner.vue', () => ({ default: defineComponent({ template: '<div />' }) }))
vi.mock('vue-chartjs', () => ({
  Line: defineComponent({ name: 'ShapingLine', props: ['data','options'], template: '<div class="line-chart" />' }),
  Bar: defineComponent({ name: 'Bar', props: ['data','options'], template: '<div class="bar-chart" />' })
}))
import UsageShapingStatsView from '../UsageShapingStatsView.vue'

const point = (id: number, name: string, before: number, after: number) => ({id,name,requests:10,comparable_requests:8,cost_comparable_requests:8,before_cost:before,after_cost:after,before_tokens:1000,after_tokens:1200,before_cache_hit_requests:2,after_cache_hit_requests:6,before_cache_read_tokens:100,after_cache_read_tokens:400,before_input_tokens:800,after_input_tokens:800})
beforeEach(() => {
  const a=point(1,'Alpha',1,2),b=point(2,'Beta',3,2)
  mocks.getShapingStats.mockResolvedValue({summary:{},breakdown:[a,b],series:[{...a,bucket:'2026-11-27T00:00:00Z'},{...b,bucket:'2026-11-27T00:00:00Z'}],buckets:['2026-11-27T00:00:00Z'],granularity:'day'})
})
describe('Usage shaping aggregate page', () => {
  it('uses the shared Select controls and reloads when trend granularity changes', async () => {
    const wrapper = mount(UsageShapingStatsView)
    await flushPromises()
    expect(wrapper.findAllComponents(Select)).toHaveLength(4)

    const granularitySelect = wrapper.findAllComponents(Select)
      .find(select => select.props('ariaLabel') === 'admin.usageShaping.trend')
    expect(granularitySelect).toBeDefined()
    mocks.getShapingStats.mockClear()
    await granularitySelect!.get('button').trigger('click')
    await flushPromises()

    const hourOption = document.body.querySelectorAll<HTMLElement>('.select-option')
    const option = [...hourOption].find(item => item.textContent?.includes('admin.usageShaping.hour'))
    expect(option).toBeDefined()
    await option!.click()
    await flushPromises()

    expect(mocks.getShapingStats.mock.lastCall?.[0].granularity).toBe('hour')
    wrapper.unmount()
  })

  it('keeps account, group, chart and text filters in sync', async () => {
    const wrapper=mount(UsageShapingStatsView)
    await flushPromises()
    expect(wrapper.findAll('tbody tr')).toHaveLength(2)
    expect(wrapper.find('tfoot').text()).toContain('$4.0000')
    const line=wrapper.findComponent({name:'ShapingLine'})
    expect(line.props('data').datasets[0].data).toEqual([4])
    expect(line.props('data').datasets[1].data).toEqual([4])
    await wrapper.find('input[type="search"]').setValue('Alpha')
    expect(wrapper.findAll('tbody tr')).toHaveLength(1)
    expect(line.props('data').datasets[0].data).toEqual([1])
    expect(line.props('data').datasets[1].data).toEqual([2])
    expect(wrapper.find('tfoot').text()).toContain('+100.0%')
    const group=wrapper.findAll('button').find(b=>b.text()==='admin.usageShaping.group')
    await group!.trigger('click');await flushPromises()
    expect(mocks.getShapingStats.mock.lastCall?.[0].dimension).toBe('group')
    expect(wrapper.findAll('tbody tr')).toHaveLength(2)
    wrapper.unmount()
  })
})

it('shows cache comparisons and charts request hit rate with the same entity filters', async () => {
 const w=mount(UsageShapingStatsView);await flushPromises()
 expect(w.get('[data-test="cache-comparison"]').text()).toContain('25.0% → 75.0%')
 const metric=w.findAll('button').find(b=>b.text()==='admin.usageShaping.cache_hit_rate')!;await metric.trigger('click')
 const line=w.findComponent({name:'ShapingLine'})
 expect(line.props('data').datasets.map((d: {data:number[]})=>d.data)).toEqual([[25],[75]])
 await w.find('input[type="search"]').setValue('Alpha')
 expect(w.findAll('tbody tr')).toHaveLength(1)
 expect(w.get('[data-test="cache-hit-rate"]').text()).toContain('25.0% → 75.0%')
 w.unmount()
})

it('uses K/M/B tokens in Chinese and keeps official cost gaps separate from usage comparisons', async () => {
 const row={...point(1,'Alpha',10,20),before_tokens:1_500_000,after_tokens:2_000_000_000,cost_comparable_requests:0}
 mocks.getShapingStats.mockResolvedValue({summary:{},breakdown:[row],series:[{...row,bucket:'2026-11-27T00:00:00Z'}],buckets:['2026-11-27T00:00:00Z'],granularity:'day'})
 const w=mount(UsageShapingStatsView);await flushPromises()
 expect(w.find('tbody').text()).toContain('1.5M → 2.0B')
 expect(w.find('tbody').text()).not.toMatch(/[万亿]/)
 expect(w.find('tbody').text()).not.toContain('$10.0000')
 expect(w.get('[data-test="before-hit-rate"]').text()).toBe('25.0%')
 expect(w.get('[data-test="after-hit-rate"]').text()).toBe('75.0%')
 expect(w.find('thead').text()).not.toContain('admin.usageShaping.cache_read')
 expect(w.find('thead').text()).not.toContain('admin.usageShaping.cacheHitRequests')
 const cost=w.findComponent({name:'ShapingLine'})
 expect(cost.props('data').datasets.map((d:{data:(number|null)[]})=>d.data)).toEqual([[null],[null]])
 w.unmount()
})
