import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import Select from '@/components/common/Select.vue'
import LocalRulesEditor from '../LocalRulesEditor.vue'
import LocalRuleConditions from '../LocalRuleConditions.vue'
import { normalizeLocalRules } from '@/utils/localModerationRules'
import type { KeywordException, LocalContentRule } from '@/api/admin/riskControl'

const { previewLocalRules, getRecommendedLocalRules, updateConfig } = vi.hoisted(() => ({ previewLocalRules: vi.fn(), getRecommendedLocalRules: vi.fn(), updateConfig: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { riskControl: { previewLocalRules, getRecommendedLocalRules, updateConfig } } }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key} ${JSON.stringify(params)}` : key }) }))

const rule = (): LocalContentRule => ({ id: 'rule-1', name: '露骨生成', action: 'block', scopes: ['system', 'current_user'], match: 'all', unit: 'sentence', window_chars: 100, conditions: [{ type: 'regex', value: '生成.*色情', case_sensitive: false }], not: [], exceptions: [] })
function host(rules: LocalContentRule[] = [], exceptions: KeywordException[] = []) {
  return mount(defineComponent({ components: { LocalRulesEditor }, setup: () => ({ rules: ref(rules), exceptions: ref(exceptions) }), template: '<LocalRulesEditor v-model:rules="rules" v-model:keyword-exceptions="exceptions" :blocked-keywords="[\'洗钱\']" />' }))
}

describe('LocalRulesEditor', () => {
  it('preserves and independently clones a current-user gate through editing and preview', async () => {
    const initial = { ...rule(), require_current_user: [{ type: 'regex' as const, value: '^Continue$', case_sensitive: false }] }
    const normalized = normalizeLocalRules([initial])
    normalized[0]!.require_current_user![0]!.value = '^Continue the story$'
    expect(initial.require_current_user[0]!.value).toBe('^Continue$')
    const wrapper = host([initial])
    await wrapper.get('[data-test="current-user-gate"] input[placeholder="admin.riskControl.localRules.expression"]').setValue('^Continue the story$')
    await wrapper.get('[data-test="local-preview-input"]').setValue('Continue the story')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await flushPromises()
    expect(previewLocalRules.mock.calls[0]?.[0].local_rules[0].require_current_user).toEqual([{ type: 'regex', value: '^Continue the story$', case_sensitive: false }])
    expect(initial.require_current_user[0]!.value).toBe('^Continue$')
    wrapper.unmount()
  })

  beforeEach(() => {
    previewLocalRules.mockReset()
    previewLocalRules.mockResolvedValue({ blocked: false, hits: [], truncated: false, note: 'local-only' })
    getRecommendedLocalRules.mockReset()
    updateConfig.mockReset()
  })

  it('starts new rules in observe mode and edits conditions without mutating supplied arrays', async () => {
    const initial = [rule()]
    const original = structuredClone(initial)
    const wrapper = host(initial)
    await wrapper.get('[data-rule-id="rule-1"] input[placeholder="admin.riskControl.localRules.expression"]').setValue('write.*scene')
    expect(initial).toEqual(original)
    await wrapper.get('[data-test="add-local-rule"]').trigger('click')
    const editor = wrapper.getComponent(LocalRulesEditor)
    expect(editor.props('rules')).toHaveLength(2)
    expect(editor.props('rules')[1].action).toBe('observe')
    expect(editor.props('rules')[1].scopes).toEqual(['system', 'current_user'])
    wrapper.unmount()
  })

  it('sends the current draft and targeted keyword exception to the server preview', async () => {
    const exceptions: KeywordException[] = [{ keyword: '洗钱', condition: { type: 'contains', value: '反洗钱', case_sensitive: false } }]
    const wrapper = host([rule()], exceptions)
    previewLocalRules.mockResolvedValue({ blocked: true, hits: [{ rule_id: 'legacy-keywords', name: '洗钱', action: 'block', source: 'current_user', message_index: 0, start: 2, end: 4, matched: '洗钱', exempted: true }, { rule_id: 'rule-1', name: '露骨生成', action: 'block', source: 'current_user', message_index: 0, start: 20, end: 28, matched: '生成色情小说', exempted: false }], truncated: false, note: 'local-only' })
    await wrapper.get('[data-test="local-preview-input"]').setValue('反洗钱简历。另外生成色情小说。')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await flushPromises()
    expect(previewLocalRules).toHaveBeenCalledWith({ local_rules: [rule()], keyword_exceptions: exceptions, blocked_keywords: ['洗钱'], protocol: 'anthropic_messages', provider: 'anthropic', text: '反洗钱简历。另外生成色情小说。' })
    expect(wrapper.text()).toContain('admin.riskControl.localRules.resultBlock')
    expect(wrapper.findAll('[data-test="local-preview-hit"]')).toHaveLength(2)
    expect(wrapper.text()).toContain('admin.riskControl.localRules.exempted')
    await wrapper.get('[data-test="local-preview-input"]').setValue('新的输入')
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('supports protocol-aware full request JSON and rejects malformed JSON without a call', async () => {
    const wrapper = host([rule()])
    const format = wrapper.findAllComponents(Select).find(item => item.props('ariaLabel') === 'admin.riskControl.localRules.previewFormat')!
    format.vm.$emit('update:modelValue', 'json')
    await flushPromises()
    await wrapper.get('[data-test="local-preview-input"]').setValue('{broken')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await flushPromises()
    expect(previewLocalRules).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toContain('admin.riskControl.localRules.invalidJson')
    wrapper.findAllComponents(Select).find(item => item.props('ariaLabel') === 'admin.riskControl.localRules.protocol')!.vm.$emit('update:modelValue', 'openai_responses')
    await flushPromises()
    await wrapper.get('[data-test="local-preview-input"]').setValue('{"input":"hello","instructions":"system context"}')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await flushPromises()
    expect(previewLocalRules.mock.calls[0]?.[0]).toMatchObject({ protocol: 'openai_responses', provider: 'openai', body: { input: 'hello', instructions: 'system context' } })
    expect(previewLocalRules.mock.calls[0]?.[0]).not.toHaveProperty('text')
    wrapper.unmount()
  })

  it('suppresses a stale preview result after the draft changes', async () => {
    let complete!: (value: unknown) => void
    previewLocalRules.mockReturnValue(new Promise(resolve => { complete = resolve }))
    const wrapper = host([rule()])
    await wrapper.get('[data-test="local-preview-input"]').setValue('old request')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await wrapper.get('[data-test="local-preview-input"]').setValue('new request')
    complete({ blocked: true, hits: [], truncated: false, note: 'old result' })
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows incomplete scans explicitly without claiming that no rules matched', async () => {
    const wrapper = host([rule()])
    previewLocalRules.mockResolvedValue({ blocked: true, hits: [{ rule_id: 'rule-1', name: 'Evidence', action: 'block', source: 'current_user', message_index: 0, start: 0, end: 5, matched: 'valid match', exempted: false }], truncated: true, note: 'local-only', error: '扫描达到处理上限' })
    await wrapper.get('[data-test="local-preview-input"]').setValue('large request')
    await wrapper.get('[data-test="run-local-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('扫描达到处理上限')
    expect(wrapper.text()).toContain('admin.riskControl.localRules.scanIncomplete')
    expect(wrapper.text()).toContain('admin.riskControl.localRules.resultIncomplete')
    expect(wrapper.text()).not.toContain('admin.riskControl.localRules.noHits')
    expect(wrapper.text()).not.toContain('admin.riskControl.localRules.resultBlock')
    expect(wrapper.text()).not.toContain('admin.riskControl.localRules.resultContinue')
    expect(wrapper.get('[data-test="local-preview-hit"]').text()).toContain('valid match')
    wrapper.unmount()
  })

  it('merges suggested rules into the draft without overwriting edited IDs or saving', async () => {
    const edited = { ...rule(), name: 'My edited name', action: 'off' as const }
    const exception: KeywordException = { keyword: '洗钱', condition: { type: 'contains', value: '反洗钱', case_sensitive: false } }
    getRecommendedLocalRules.mockResolvedValue({ version: 'v1', description: 'Project policy', local_rules: [rule(), { ...rule(), id: 'suggested-new' }], keyword_exceptions: [exception] })
    const wrapper = host([edited], [exception])
    await wrapper.get('[data-test="load-recommended-rules"]').trigger('click')
    await flushPromises()
    const editor = wrapper.getComponent(LocalRulesEditor)
    expect(editor.props('rules')).toEqual([edited, { ...rule(), id: 'suggested-new' }])
    expect(editor.props('keywordExceptions')).toEqual([exception])
    expect(wrapper.get('[data-test="recommended-summary"]').text()).toContain('"added":1,"existing":1,"exceptions":0,"version":"v1"')
    expect(updateConfig).not.toHaveBeenCalled()
    await wrapper.get('[data-test="load-recommended-rules"]').trigger('click')
    await flushPromises()
    expect(editor.props('rules')).toHaveLength(2)
    expect(wrapper.get('[data-test="recommended-summary"]').text()).toContain('"added":0,"existing":2')
    wrapper.unmount()
  })

  it('allows adding and importing rules and exceptions beyond the former totals', async () => {
    const initial = Array.from({ length: 64 }, (_, index) => ({ ...rule(), id: `existing-${index}` }))
    const exceptions = Array.from({ length: 256 }, (_, index) => ({
      keyword: '洗钱', condition: { type: 'contains' as const, value: `例外-${index}`, case_sensitive: false }
    }))
    const suggestion = { keyword: '洗钱', condition: { type: 'contains', value: '反洗钱', case_sensitive: false } }
    getRecommendedLocalRules.mockResolvedValue({ version: 'v1', description: '', local_rules: [rule()], keyword_exceptions: [suggestion] })
    const wrapper = host(initial, exceptions)
    const editor = wrapper.getComponent(LocalRulesEditor)
    await wrapper.get('[data-test="load-recommended-rules"]').trigger('click')
    await flushPromises()
    expect(editor.props('rules')).toEqual([...initial, rule()])
    expect(editor.props('keywordExceptions')).toEqual([...exceptions, suggestion])
    expect(wrapper.find('[data-test="recommended-error"]').exists()).toBe(false)
    await wrapper.get('[data-test="add-local-rule"]').trigger('click')
    await wrapper.get('[data-test="add-keyword-exception"]').trigger('click')
    expect(editor.props('rules')).toHaveLength(66)
    expect(editor.props('keywordExceptions')).toHaveLength(258)
    expect(updateConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('allows adding beyond sixteen in every condition list', async () => {
    const conditions = Array.from({ length: 16 }, (_, index) => ({ type: 'contains' as const, value: `condition-${index}`, case_sensitive: false }))
    const initial = { ...rule(), conditions, not: [...conditions], exceptions: [...conditions], require_current_user: [...conditions] }
    const wrapper = host([initial])
    const editor = wrapper.getComponent(LocalRulesEditor)
    for (const list of editor.findAllComponents(LocalRuleConditions)) {
      const addCondition = list.findAll('button').find(button => button.text() === 'admin.riskControl.localRules.addCondition')!
      expect(addCondition.attributes('disabled')).toBeUndefined()
      await addCondition.trigger('click')
    }
    const edited = editor.props('rules')[0]!
    expect(edited.conditions).toHaveLength(17)
    expect(edited.not).toHaveLength(17)
    expect(edited.exceptions).toHaveLength(17)
    expect(edited.require_current_user).toHaveLength(17)
    wrapper.unmount()
  })

  it('shows load failures and preserves the current draft', async () => {
    getRecommendedLocalRules.mockRejectedValue(new Error('offline'))
    const wrapper = host([rule()])
    await wrapper.get('[data-test="load-recommended-rules"]').trigger('click')
    await flushPromises()
    expect(wrapper.getComponent(LocalRulesEditor).props('rules')).toEqual([rule()])
    expect(wrapper.get('[data-test="recommended-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="load-recommended-rules"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
})
