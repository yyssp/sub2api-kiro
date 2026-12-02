import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import CacheCompensationFields from '@/components/admin/CacheCompensationFields.vue'
import Toggle from '@/components/common/Toggle.vue'
import { createDefaultCacheStrategyConfig } from '../cacheStrategyTemplates'
import { createCacheStrategyDrafts } from '../cacheStrategyEditor'
vi.mock('vue-i18n', () => ({useI18n: () => ({t: (key: string) => key})}))

describe('post-strategy compensation controls', () => {
 it('initializes identity values and preserves configured numbers when disabled', async () => {
  const config = ref(createDefaultCacheStrategyConfig('prefix'))
  const wrapper = mount(defineComponent({components:{CacheCompensationFields},setup:()=>({config}),template:'<CacheCompensationFields v-model="config" />'}))
  expect(config.value.compensation).toBeUndefined()
  wrapper.findAllComponents(Toggle)[0]!.vm.$emit('update:modelValue',true)
  await wrapper.vm.$nextTick()
  expect(config.value.compensation).toMatchObject({enabled:true,cache_read_multiplier:1,cache_creation_multiplier:1,output_multiplier:1})
  const read = wrapper.findAll('input[type="number"]')[0]!
  await read.setValue('1.5')
  expect(config.value.compensation?.cache_read_multiplier).toBe(1.5)
  wrapper.findAllComponents(Toggle)[0]!.vm.$emit('update:modelValue',false)
  await wrapper.vm.$nextTick()
  expect(config.value.compensation?.enabled).toBe(false)
  expect(config.value.compensation?.cache_read_multiplier).toBe(1.5)
  wrapper.unmount()
 })
 it('retains independent compensation and retry settings across mode changes', () => {
  const config=createDefaultCacheStrategyConfig('prefix')
  config.compensation={enabled:true,apply_to:'stream',cache_read_multiplier:1.5,cache_creation_multiplier:1.3,output_threshold_tokens:2000,output_multiplier:1.7,cost_floor_enabled:true,cost_floor_margin_percent:20}
  config.stream={pre_output_retry_enabled:false,first_output_timeout_seconds:0}
  const next=createCacheStrategyDrafts().switch(config,'anthropic','prefix','gemini','prefix_tool_plus')
  expect(next.compensation).toEqual(config.compensation)
  expect(next.compensation).not.toBe(config.compensation)
  expect(next.stream).toEqual({pre_output_retry_enabled:false,first_output_timeout_seconds:0})
 })
})


it('separates stream controls without hiding Anthropic cache write compensation', () => {
 const config=createDefaultCacheStrategyConfig('prefix')
 config.compensation={enabled:true,apply_to:'all',cache_read_multiplier:1.2,cache_creation_multiplier:1.3,output_threshold_tokens:2000,output_multiplier:1.4,cost_floor_enabled:false,cost_floor_margin_percent:0}
 const compensation=mount(CacheCompensationFields,{props:{modelValue:config,section:'compensation'}})
 expect(compensation.text()).toContain('admin.cacheStrategies.compensation.write')
 expect(compensation.text()).not.toContain('admin.cacheStrategies.compensation.streamTitle')
 const stream=mount(CacheCompensationFields,{props:{modelValue:config,section:'stream'}})
 expect(stream.text()).toContain('admin.cacheStrategies.compensation.streamTitle')
 expect(stream.text()).not.toContain('admin.cacheStrategies.compensation.enabled')
 expect(config.compensation.cache_creation_multiplier).toBe(1.3)
 compensation.unmount();stream.unmount()
})
