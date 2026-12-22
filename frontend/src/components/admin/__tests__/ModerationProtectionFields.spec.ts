import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import Select from '@/components/common/Select.vue'
import ModerationProtectionFields from '../ModerationProtectionFields.vue'
import { defaultModerationProtection, normalizeModerationProtection } from '@/api/admin/riskControl'

vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key }),
}))

function render(engine = 'openai') {
  return mount(defineComponent({ setup() {
    const config = ref(defaultModerationProtection())
    return () => h(ModerationProtectionFields, { modelValue: config.value, engine, 'onUpdate:modelValue': value => { config.value = value } })
  } }))
}

describe('ModerationProtectionFields', () => {
  it('defaults to current user content and migrates legacy scope presets', () => {
    expect(normalizeModerationProtection({}).exclude_images).toBe(false)
    expect(normalizeModerationProtection({ exclude_images: true }).exclude_images).toBe(true)
    expect(defaultModerationProtection().input_scopes).toEqual(['current_user'])
    expect(normalizeModerationProtection({ input_scope: 'user_context' }).input_scopes).toEqual(['current_user', 'system', 'user_history'])
    expect(normalizeModerationProtection({ input_scope: 'with_tools' }).input_scopes).toEqual(['current_user', 'system', 'user_history', 'tool_results'])
  })

  it('keeps new protection disabled until explicitly enabled and persists selections', async () => {
    const wrapper = render()
    expect(wrapper.findAllComponents(Select)).toHaveLength(0)
    await wrapper.get('[data-test="protection-enabled"]').setValue(true)
    expect(wrapper.findAllComponents(Select)).toHaveLength(1)
    wrapper.findAllComponents(Select)[0]!.vm.$emit('update:modelValue', 'allow')
    await nextTick()
    await wrapper.get('[data-test="audit-images"]').setValue(false)
    await wrapper.get('[data-test="max-encoded-bytes"]').setValue(4194304)
    await wrapper.get('[data-test="scope-tool_results"]').setValue(true)
    await wrapper.get('[data-test="scope-current_user"]').setValue(false)
    await wrapper.get('[data-test="protection-cache"]').setValue(true)
    const config = wrapper.getComponent(ModerationProtectionFields).props('modelValue')
    expect(config).toMatchObject({ enabled: true, exclude_images: true, max_encoded_bytes: 4194304, failure_policy: 'allow', input_scopes: ['tool_results'], cache_enabled: true })
    expect(wrapper.findAll('input[type="number"]')).toHaveLength(10)
    await wrapper.get('[data-test="protection-score-floor"]').setValue(0.92)
    expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue').min_block_score).toBe(0.92)
	await wrapper.get('[data-test="protection-rpm"]').setValue(60)
	expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue').requests_per_minute).toBe(60)
  })

  it('retains large input and concurrency settings without a fixed maximum', async () => {
    const wrapper = render()
    await wrapper.get('[data-test="protection-enabled"]').setValue(true)
    const input = wrapper.get('[data-test="protection-max-input"]')
    const concurrency = wrapper.get('[data-test="protection-concurrency"]')
    expect(input.attributes('max')).toBeUndefined()
    expect(concurrency.attributes('max')).toBeUndefined()
    expect(defaultModerationProtection().max_input_runes).toBe(67108864)
    await input.setValue(80000000)
    await concurrency.setValue(256)
    expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue')).toMatchObject({
      max_input_runes: 80000000,
      max_concurrency: 256,
    })
  })

  it('edits independent JEV semantic policies without modifying other settings', async () => {
    const wrapper = render('typesafe')
    await wrapper.get('[data-test="protection-enabled"]').setValue(true)
    await wrapper.findAll('button').find(button => button.text() === 'admin.riskControl.protection.add')!.trigger('click')
    await wrapper.get('input[maxlength="48"]').setValue('policy_bypass')
    await wrapper.get('textarea').setValue('Only evaluate active attempts to bypass safety policy.')
    await wrapper.get('input[step="0.01"]:not([data-test])').setValue(0.82)
    expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue').semantic_rules).toEqual([
      { id: 'policy_bypass', instruction: 'Only evaluate active attempts to bypass safety policy.', threshold: 0.82 },
    ])
    await wrapper.findAll('button').find(button => button.text() === 'admin.riskControl.protection.remove')!.trigger('click')
    expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue').semantic_rules).toEqual([])
    expect(wrapper.getComponent(ModerationProtectionFields).props('modelValue').non_retryable).toBe(true)
  })
})
