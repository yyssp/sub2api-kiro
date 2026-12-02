import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import CacheShapingFields from '../CacheShapingFields.vue'
import CacheUsageFields from '../CacheUsageFields.vue'
import GeminiCacheStrategyFields from '../GeminiCacheStrategyFields.vue'
import { createDefaultCacheStrategyConfig } from '@/views/admin/cacheStrategyTemplates'

vi.mock('vue-i18n', async () => ({...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key })}))

it('editing a bucket affects only its selected independent Plus profile', async () => {
  const config = ref(createDefaultCacheStrategyConfig('prefix_tool_plus'))
  config.value.tool_plus!.non_stream.mode = 'custom'
  config.value.tool_plus!.small_request.enabled = true
  config.value.tool_plus!.small_request.mode = 'custom'
  const before = JSON.parse(JSON.stringify(config.value))
  const host = mount(defineComponent({components:{CacheShapingFields},setup:()=>({config}),template:'<CacheShapingFields v-model="config" />'}))
  await host.find('[data-profile="nonStreamProfile"][data-bucket="cache_creation"][data-shaping-field="multiplier"]').setValue('4.5')
  before.tool_plus!.non_stream.profile.cache_creation.multiplier = 4.5
  expect(config.value).toEqual(before)
  expect(host.text()).toContain('admin.cacheStrategies.modules.exceptionsHint')
  expect(host.findAll('[data-profile][data-bucket][data-shaping-field=multiplier]').length).toBe(12)
  host.unmount()
})

it('closing an override retains its custom values and restores them when reopened', async () => {
  const config = ref(createDefaultCacheStrategyConfig('prefix_tool_plus'))
  config.value.tool_plus!.non_stream.mode='custom'
  config.value.tool_plus!.non_stream.profile.output.multiplier=3.7
  const host=mount(CacheShapingFields,{props:{modelValue:config.value}})
  config.value.tool_plus!.non_stream.mode='inherit'
  await host.setProps({modelValue:{...config.value}})
  expect(host.find('[data-profile="nonStreamProfile"]').exists()).toBe(false)
  config.value.tool_plus!.non_stream.mode='custom'
  await host.setProps({modelValue:{...config.value}})
  expect((host.find('[data-profile="nonStreamProfile"][data-bucket="output"][data-shaping-field="multiplier"]').element as HTMLInputElement).value).toBe('3.7')
  host.unmount()
})

describe('Gemini module dependencies', () => {
  it('disabled output protection retains uplift values and disables dependent inputs', async () => {
    const config=createDefaultCacheStrategyConfig('prefix','gemini')
    config.usage.final_output_guard_enabled=false
    config.usage.output_uplift_enabled=true
    config.usage.output_uplift_percent=47
    const before=structuredClone(config)
    const host=mount(GeminiCacheStrategyFields,{props:{modelValue:config}})
    const output=host.find('[data-cache-module="admin.cacheStrategies.modules.final"]')
    expect(output.findAll('input[disabled]').length).toBe(4)
    expect(config).toEqual(before)
    expect(host.text()).not.toContain('cache_creation')
    host.unmount()
  })
})


it('edits only the selected usage bucket and preserves inactive output settings', async () => {
  const config = ref(createDefaultCacheStrategyConfig('prefix'))
  config.value.usage.cache_read.mode = 'sample_target'
  config.value.usage.final_output_guard_enabled = false
  config.value.usage.output_uplift_enabled = true
  config.value.usage.output_uplift_percent = 47
  const before = JSON.parse(JSON.stringify(config.value.usage.output))
  const host = mount(defineComponent({components:{CacheUsageFields}, setup:()=>({config}), template:'<CacheUsageFields v-model="config" />'}))
  const read = host.findAll('h4').find(h => h.text().includes('usageCacheRead'))!.element.parentElement!.parentElement!
  const inputs = read.querySelectorAll('input')
  const target = inputs[0] as HTMLInputElement
  target.value = '12345'
  target.dispatchEvent(new Event('input', {bubbles:true}))
  await host.vm.$nextTick()
  expect(config.value.usage.cache_read.target_tokens).toBe(12345)
  expect(config.value.usage.output).toEqual(before)
  expect(config.value.usage.output_uplift_percent).toBe(47)
  expect(host.findAll('input[disabled]').length).toBe(4)
  host.unmount()
})
