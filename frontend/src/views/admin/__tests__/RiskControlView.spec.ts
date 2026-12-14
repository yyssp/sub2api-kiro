import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'

import RiskControlView from '../RiskControlView.vue'
import type { ContentModerationAPIKeyStatus, ContentModerationConfig, ContentModerationLog, UpdateContentModerationConfig } from '@/api/admin/riskControl'

const {
  getConfig,
  updateConfig,
  getStatus,
  listLogs,
  getGroups,
  getProxies,
  testAPIKeys,
  getRecommendedLocalRules,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  getConfig: vi.fn(),
  updateConfig: vi.fn(),
  getStatus: vi.fn(),
  listLogs: vi.fn(),
  getGroups: vi.fn(),
  getProxies: vi.fn(),
  testAPIKeys: vi.fn(),
  getRecommendedLocalRules: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    riskControl: {
      getConfig,
      updateConfig,
      getStatus,
      listLogs,
      testAPIKeys,
      getRecommendedLocalRules,
      deleteFlaggedHash: vi.fn(),
      clearFlaggedHashes: vi.fn(),
      unbanUser: vi.fn(),
    },
    groups: {
      getAll: getGroups,
    },
    proxies: {
      getAll: getProxies,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: (_err: unknown, fallback: string) => fallback,
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (key === 'admin.riskControl.preBlockAPIKeyLoadSummary') {
          return `同步并发 ${params?.active} / 可用 Key ${params?.available}，累计 ${params?.total} 次，worker：${params?.workerActive} / ${params?.workerTotal}`
        }
        return key.replace(/\{(\w+)\}/g, (_, token) => String(params?.[token] ?? `{${token}}`))
      },
    }),
  }
})

const baseConfig = (): ContentModerationConfig => ({
  enabled: true,
  mode: 'pre_block',
  base_url: 'https://api.openai.com',
  model: 'omni-moderation-latest',
  proxy_id: null,
  api_key_configured: false,
  api_key_masked: '',
  api_key_count: 0,
  api_key_masks: [],
  api_key_statuses: [],
  timeout_ms: 3000,
  sample_rate: 100,
  all_groups: true,
  group_ids: [],
  record_non_hits: false,
  worker_count: 4,
  queue_size: 32768,
  block_status: 403,
  block_message: '内容审计命中风险规则，请调整输入后重试',
  email_on_hit: true,
  auto_ban_enabled: true,
  ban_threshold: 10,
  violation_window_hours: 720,
  retry_count: 2,
  hit_retention_days: 180,
  non_hit_retention_days: 3,
  pre_hash_check_enabled: false,
  blocked_keywords: [],
  keyword_blocking_mode: 'keyword_and_api',
  cyber_policy_exclude_from_ban_count: false,
  thresholds: {
    harassment: 0.98,
    sexual: 0.65,
  },
  model_filter: {
    type: 'all',
    models: [],
  },
})

const runtimeStatus = () => ({
  enabled: true,
  risk_control_enabled: true,
  mode: 'pre_block',
  worker_count: 4,
  max_workers: 32,
  active_workers: 0,
  idle_workers: 4,
  queue_size: 32768,
  queue_length: 0,
  queue_usage_percent: 0,
  enqueued: 0,
  dropped: 0,
  processed: 0,
  errors: 0,
  pre_block_active: 0,
  pre_block_checked: 0,
  pre_block_allowed: 0,
  pre_block_blocked: 0,
  pre_block_errors: 0,
  pre_block_avg_latency_ms: 0,
  pre_block_api_key_active: 0,
  pre_block_api_key_available_count: 0,
  pre_block_api_key_total_calls: 0,
  pre_block_api_key_loads: [],
  api_key_statuses: [],
  flagged_hash_count: 0,
  last_cleanup_deleted_hit: 0,
  last_cleanup_deleted_non_hit: 0,
})

const AppLayoutStub = { template: '<div><slot /></div>' }
const BaseDialogStub = defineComponent({
  props: {
    show: {
      type: Boolean,
      default: false,
    },
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})
const SelectControlStub = defineComponent({
  props: {
    modelValue: { type: [String, Number, Boolean, null], default: null },
    options: { type: Array, default: () => [] },
    disabled: { type: Boolean, default: false },
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    return () => h('select', {
      value: props.modelValue ?? '',
      disabled: props.disabled,
      onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
    }, (props.options as Array<{ value: string | number | boolean | null; label: string }>).map(option =>
      h('option', { value: option.value }, option.label),
    ))
  },
})
const ModelWhitelistSelectorStub = defineComponent({
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    const onInput = (event: Event) => {
      const value = (event.target as HTMLInputElement).value
      emit(
        'update:modelValue',
        value
          .split(/[,\n]/)
          .map((item) => item.trim())
          .filter(Boolean)
      )
    }
    return () =>
      h('input', {
        'data-test': 'model-filter-input',
        value: (props.modelValue as string[]).join('\n'),
        onInput,
      })
  },
})

function findButtonByText(wrapper: VueWrapper, text: string): DOMWrapper<HTMLButtonElement> {
  const button = wrapper.findAll<HTMLButtonElement>('button').find((item) => item.text().includes(text))
  if (!button) {
    throw new Error(`button not found: ${text}`)
  }
  return button
}

describe('admin RiskControlView', () => {
  beforeEach(() => {
    getConfig.mockReset()
    updateConfig.mockReset()
    getStatus.mockReset()
    listLogs.mockReset()
    getGroups.mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    testAPIKeys.mockReset()
    getRecommendedLocalRules.mockReset()

    getConfig.mockResolvedValue(baseConfig())
    getStatus.mockResolvedValue(runtimeStatus())
    listLogs.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    getGroups.mockResolvedValue([])
    getProxies.mockResolvedValue([])
    updateConfig.mockImplementation(async (payload: UpdateContentModerationConfig) => ({
      ...baseConfig(),
      ...payload,
      model_filter: payload.model_filter ?? baseConfig().model_filter,
      api_key_configured: false,
      api_key_masked: '',
      api_key_count: 0,
      api_key_masks: [],
      api_key_statuses: [],
    }))
  })

  it('offers only destination groups without group blocking and outside the review scope', async () => {
    getConfig.mockResolvedValue({ ...baseConfig(), mode: 'reroute', all_groups: false, group_ids: [1], reroute: { group_id: 2 } })
    getGroups.mockResolvedValue([
      { id: 1, name: 'Source', platform: 'openai', security_policy_enabled: false },
      { id: 2, name: 'Destination', platform: 'openai', security_policy_enabled: false },
      { id: 3, name: 'Blocked', platform: 'openai', security_policy_enabled: true },
      { id: 4, name: 'Other platform', platform: 'gemini', security_policy_enabled: false },
    ])
    const selectStub = defineComponent({
      props: ['options', 'modelValue'],
      template: '<select :value="modelValue"><option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option></select>',
    })
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: selectStub,
          Toggle: true,
          Pagination: true,
          ProxySelector: true,
        },
      },
    })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.basic').trigger('click')
    expect(wrapper.get('[data-test="reroute-group"]').findAll('option').map(option => option.text())).toEqual(['Destination'])
    expect(wrapper.text()).not.toContain('admin.riskControl.hitRetentionDays')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.retention').trigger('click')
    expect(wrapper.text()).toContain('admin.riskControl.hitRetentionDays')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.scope').trigger('click')
    expect(findButtonByText(wrapper, 'admin.riskControl.allGroups').attributes()).toHaveProperty('disabled')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      mode: 'reroute', all_groups: false, group_ids: [1], reroute: { group_id: 2 },
    }))
    wrapper.unmount()
  })

  it.each(['openai', 'typesafe'] as const)('shows the selected draft engine keys while %s remains active', async (activeEngine) => {
    const openaiKey: ContentModerationAPIKeyStatus = {
      index: 1, key_hash: 'openai-hash', masked: '********oa01', status: 'frozen',
      failure_count: 1, success_count: 0, last_error: '', last_latency_ms: 100,
      last_http_status: 429, last_tested: false, configured: true,
    }
    const typesafeKey: ContentModerationAPIKeyStatus = { ...openaiKey, key_hash: 'typesafe-hash', masked: '********ts02', status: 'ok', failure_count: 0, success_count: 1, last_http_status: 200 }
    const profiles = {
      openai: { ...baseConfig(), engine: 'openai' as const, api_key_configured: true, api_key_count: 1, api_key_statuses: [openaiKey] },
      typesafe: { ...baseConfig(), engine: 'typesafe' as const, api_key_configured: true, api_key_count: 1, api_key_statuses: [typesafeKey] },
    }
    const otherEngine = activeEngine === 'openai' ? 'typesafe' : 'openai'
    getConfig.mockResolvedValue({ ...profiles[activeEngine], engine_configs: profiles })
    getStatus.mockResolvedValue({ ...runtimeStatus(), engine: activeEngine, api_key_statuses: profiles[activeEngine].api_key_statuses })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: SelectControlStub, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    const engine = () => wrapper.findComponent('[data-test="audit-engine-select"]')
    const keyPanel = () => wrapper.get('[data-test="audit-key-statuses"]')
    expect(keyPanel().text()).toContain(profiles[activeEngine].api_key_statuses[0].masked)
    engine().vm.$emit('update:modelValue', otherEngine)
    await flushPromises()
    expect(keyPanel().text()).toContain(profiles[otherEngine].api_key_statuses[0].masked)
    expect(keyPanel().text()).not.toContain(profiles[activeEngine].api_key_statuses[0].masked)
    expect(keyPanel().text()).toContain(otherEngine === 'openai' ? 'admin.riskControl.apiKeyStatusFrozen' : 'admin.riskControl.apiKeyStatusOk')
    await findButtonByText(wrapper, 'admin.riskControl.refreshStatus').trigger('click')
    await flushPromises()
    expect(keyPanel().text()).toContain(profiles[otherEngine].api_key_statuses[0].masked)
    expect(keyPanel().text()).not.toContain(profiles[activeEngine].api_key_statuses[0].masked)
    engine().vm.$emit('update:modelValue', activeEngine)
    await flushPromises()
    expect(keyPanel().text()).toContain(profiles[activeEngine].api_key_statuses[0].masked)
    expect(keyPanel().text()).not.toContain(profiles[otherEngine].api_key_statuses[0].masked)
    expect(updateConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('renders image safety rejections as log-only hits, not audit errors', async () => {
    const row: ContentModerationLog = {
      engine_meta: null, id: 1, request_id: 'req-1', user_id: 100, user_email: 'u@example.com',
      api_key_id: 9, api_key_name: 'key', group_id: 7, group_name: 'img', endpoint: '/v1/images/generations',
      provider: 'openai', model: 'gpt-image-2', mode: 'risk_control_log_only', action: 'image_safety', flagged: true,
      highest_category: 'image_safety', highest_score: 1, matched_keyword: '', category_scores: {}, threshold_snapshot: {},
      input_excerpt: 'draw something', upstream_latency_ms: null,
      error: 'upstream_status=400\nYour request was rejected by the safety system.',
      violation_count: 0, auto_banned: false, email_sent: false, user_status: 'active', queue_delay_ms: null,
      created_at: '2026-11-27T00:00:00Z',
    }
    listLogs.mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: SelectControlStub, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()

    const badge = wrapper.findAll('span.rounded-md').find((el) => el.text() === 'admin.riskControl.action.imageSafety')
    expect(badge).toBeDefined()
    expect(badge!.classes()).toContain('bg-pink-100')
    expect(badge!.classes()).not.toContain('bg-amber-100')
  })

  it.each([
    ['security_policy_block', false, 'blockRequest', 'bg-red-100'],
    ['security_policy_session_block', false, 'blockSession', 'bg-red-100'],
    ['security_policy_block', true, 'overturned', 'bg-amber-100'],
  ] as const)('renders group policy outcome %s (overturned=%s)', async (action, overturned, label, color) => {
    const row = {id: 81, action, overturned, flagged: true, category_scores: {}, threshold_snapshot: {}, created_at: '2026-11-30T00:00:00Z'};
    listLogs.mockResolvedValue({items: [row], total: 1, page: 1, page_size: 20, pages: 1});
    const wrapper = mount(RiskControlView, {global: {stubs: {AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true}}});
    await flushPromises();
    const badge = wrapper.get('[data-test="result-badge-81"]');
    expect(badge.text()).toBe(`admin.riskControl.secpol.${label}`);
    expect(badge.classes()).toContain(color);
    wrapper.unmount();
  });

  it('explains local rule sources, positions and exceptions in log details', async () => {
    const row = {
      id: 88, action: 'keyword_block', flagged: true, highest_category: 'local_rule', highest_score: 1,
      category_scores: {}, threshold_snapshot: {}, input_excerpt: 'rule audit excerpt',
      created_at: '2026-12-04T00:00:00Z',
      engine_meta: { engine: 'local_rules', model: '', rules_version: '', skipped_images: 0, local_rules_truncated: true, local_rule_hits: [
        { rule_id: 'local-1', name: 'Review request', action: 'block', source: 'current_user', message_index: 2, start: 3, end: 10, matched: 'request hit', exempted: false },
        { rule_id: 'legacy-keywords', name: 'keyword', action: 'block', source: 'legacy', message_index: -1, start: 12, end: 20, matched: 'normal phrase', exempted: true },
      ] },
    }
    listLogs.mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20, pages: 1 })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await wrapper.get('button[title="rule audit excerpt"]').trigger('click')
    expect(wrapper.get('[data-test="audit-stage"]').text()).toContain('admin.riskControl.auditStages.precheck')
    expect(wrapper.get('[data-test="audit-engine-meta"]').text()).toContain('admin.riskControl.localRules.engine')
    const details = wrapper.get('[data-test="audit-local-rule-hits"]')
    expect(details.findAll('[data-test="local-rule-hit"]')).toHaveLength(2)
    expect(details.text()).toContain('Review request')
    expect(details.text()).toContain('local-1')
    expect(details.text()).toContain('admin.riskControl.localRules.scopes.current_user')
    expect(details.text()).toContain('admin.riskControl.localRules.position')
    expect(details.text()).toContain('admin.riskControl.localRules.exempted')
    expect(details.get('[data-test="local-hits-truncated"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it.each([
    ['keyword_block', undefined, 'precheck', 'precheckKeywordSource'],
    ['hash_block', undefined, 'precheck', 'precheckHashSource'],
    ['security_policy_block', undefined, 'precheck', 'precheckSecurityPolicySource'],
    ['error', { engine: 'openai', model: '', rules_version: '', skipped_images: 0, failure_reason: 'inspection_failed', final_assessment: 'incomplete' }, 'incomplete', 'OpenAI'],
    ['error', { engine: 'openai', model: '', rules_version: '', skipped_images: 0, failure_disposition: 'blocked' }, 'incomplete', 'OpenAI'],
    ['block', { engine: 'qwen', model: 'qwen-max', rules_version: '', skipped_images: 0 }, 'channel', 'Qwen'],
    ['block', undefined, 'unknown', 'unknownAuditSource'],
    ['reroute', undefined, 'unknown', 'unknownAuditSource'],
    ['reroute', undefined, 'precheck', 'precheckKeywordSource', 'keyword'],
    ['reroute', undefined, 'precheck', 'precheckHashSource', 'hash'],
    ['allow', undefined, 'unknown', 'unknownAuditSource'],
  ] as const)('identifies audit stage and source for %s records', async (action, engineMeta, stage, source, highestCategory = '') => {
    const excerpt = `stage-${action}-${stage}`
    listLogs.mockResolvedValue({
      items: [{ id: 99, action, engine_meta: engineMeta, highest_category: highestCategory, flagged: action !== 'allow', input_excerpt: excerpt, category_scores: {}, threshold_snapshot: {}, created_at: '2026-12-05T00:00:00Z' }],
      total: 1, page: 1, page_size: 20, pages: 1,
    })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    if (stage === 'unknown') {
      expect(wrapper.find('[data-test="audit-stage-99"]').exists()).toBe(false)
    } else {
      expect(wrapper.get('[data-test="audit-stage-99"]').text()).toContain(`admin.riskControl.auditStages.${stage}`)
    }
    await wrapper.get(`button[title="${excerpt}"]`).trigger('click')
    expect(wrapper.get('[data-test="audit-stage"]').text()).toContain(`admin.riskControl.auditStages.${stage}`)
    expect(wrapper.get('[data-test="audit-engine-meta"]').text()).toContain(typeof source === 'string' && ['OpenAI', 'Qwen'].includes(source) ? source : `admin.riskControl.${source}`)
    wrapper.unmount()
  })

  it('shows an empty key panel for an unconfigured draft engine', async () => {
    getStatus.mockResolvedValue({ ...runtimeStatus(), api_key_statuses: [{ masked: '********oa01', configured: true, status: 'ok' }] })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    wrapper.findComponent('[data-test="audit-engine-select"]').vm.$emit('update:modelValue', 'typesafe')
    await flushPromises()
    expect(wrapper.get('[data-test="audit-key-statuses"]').text()).toContain('admin.riskControl.apiKeyHealthEmpty')
    expect(wrapper.get('[data-test="audit-key-statuses"]').text()).not.toContain('********oa01')
    expect(updateConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows channel configuration status without exposing key values on the overview', async () => {
    getConfig.mockResolvedValue({ ...baseConfig(), api_key_configured: true, api_key_count: 1, api_key_masked: 'sk-secret-tail', api_key_masks: ['sk-secret-tail'] })
    getStatus.mockResolvedValue({ ...runtimeStatus(), api_key_statuses: [{ masked: 'sk-secret-tail', configured: true, status: 'ok' }] })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    const overview = wrapper.get('[data-test="moderation-channel-overview"]')
    expect(overview.text()).toContain('admin.riskControl.channelOverviewTitle')
    expect(overview.text()).toContain('OpenAI')
    expect(overview.text()).not.toContain('sk-secret-tail')
    await findButtonByText(wrapper, 'admin.riskControl.channelOverviewManage').trigger('click')
    expect(wrapper.find('[data-test="direct-mode-config"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('loads local rule drafts and submits rules with targeted exceptions', async () => {
    const localRules = [{ id: 'local-1', name: 'Local rule', action: 'observe' as const, scopes: ['system' as const, 'current_user' as const], match: 'all' as const, unit: 'sentence' as const, window_chars: 80, conditions: [{ type: 'regex' as const, value: '生成.*色情', case_sensitive: false }], not: [], exceptions: [] }]
    const exceptions = [{ keyword: '洗钱', condition: { type: 'contains' as const, value: '反洗钱', case_sensitive: false } }]
    getConfig.mockResolvedValue({ ...baseConfig(), blocked_keywords: ['洗钱'], local_rules: localRules, keyword_exceptions: exceptions })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.keywords').trigger('click')
    expect(wrapper.find('[data-test="local-rules-editor"]').exists()).toBe(true)
    await wrapper.get('[data-rule-id="local-1"] input[placeholder="admin.riskControl.localRules.name"]').setValue('Edited rule')
    expect(localRules[0]?.name).toBe('Local rule')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({ local_rules: [{ ...localRules[0], name: 'Edited rule' }], keyword_exceptions: exceptions, blocked_keywords: ['洗钱'] }))
    wrapper.unmount()
  })

  it('loads, edits and saves legacy null arrays and can reopen a null save response', async () => {
    const rawRule = { id: 'old-rule', name: 'Old rule', action: 'block' as const, scopes: ['current_user' as const], match: 'any' as const, unit: 'message' as const, window_chars: 0, conditions: [{ type: 'contains' as const, value: 'blocked', case_sensitive: false }], not: null, exceptions: null }
    getConfig.mockResolvedValue({ ...baseConfig(), local_rules: [rawRule], keyword_exceptions: null })
    updateConfig.mockImplementation(async (payload: UpdateContentModerationConfig) => ({ ...baseConfig(), ...payload, local_rules: payload.local_rules?.map(rule => ({ ...rule, not: null, exceptions: null })), keyword_exceptions: null }))
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.keywords').trigger('click')
    await wrapper.get('[data-rule-id="old-rule"] input[placeholder="admin.riskControl.localRules.name"]').setValue('Updated old rule')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({ local_rules: [{ ...rawRule, name: 'Updated old rule', not: [], exceptions: [] }], keyword_exceptions: [] }))
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.keywords').trigger('click')
    expect(wrapper.get('[data-rule-id="old-rule"] input[placeholder="admin.riskControl.localRules.name"]').element).toHaveProperty('value', 'Updated old rule')
    expect(rawRule.not).toBeNull()
    wrapper.unmount()
  })

  it('loads suggested rules as a draft and applies them only through save config', async () => {
    const suggested = { id: 'project-rule', name: 'Project rule', action: 'observe' as const, scopes: ['current_user' as const], match: 'any' as const, unit: 'sentence' as const, window_chars: 0, conditions: [{ type: 'contains' as const, value: 'project phrase', case_sensitive: false }], not: [], exceptions: [] }
    getRecommendedLocalRules.mockResolvedValue({ version: 'project-v1', description: 'Project policy', local_rules: [suggested], keyword_exceptions: [] })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.keywords').trigger('click')
    await wrapper.get('[data-test="load-recommended-rules"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-rule-id="project-rule"]').exists()).toBe(true)
    expect(updateConfig).not.toHaveBeenCalled()
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({ local_rules: [suggested] }))
    wrapper.unmount()
  })

  it('preserves both engine drafts and saves thresholds independently', async () => {
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await wrapper.get('[data-test="audit-base-url"]').setValue('https://openai-edited.example')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.riskThresholds').trigger('click')
    await wrapper.get('[data-test="risk-threshold-sexual"]').setValue('73')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    const engine = () => wrapper.findComponent('[data-test="audit-engine-select"]')
    engine().vm.$emit('update:modelValue', 'typesafe')
    await flushPromises()
    expect((wrapper.get('[data-test="audit-model"]').element as HTMLInputElement).value).toBe('jev-latest')
    await wrapper.get('[data-test="audit-base-url"]').setValue('https://typesafe-edited.example')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.riskThresholds').trigger('click')
    expect((wrapper.get('[data-test="risk-threshold-sexual"]').element as HTMLInputElement).value).toBe('65')
    await wrapper.get('[data-test="risk-threshold-sexual"]').setValue('91')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    engine().vm.$emit('update:modelValue', 'openai')
    await flushPromises()
    expect((wrapper.get('[data-test="audit-base-url"]').element as HTMLInputElement).value).toBe('https://openai-edited.example')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({ engine: 'openai', engine_configs: {
      openai: expect.objectContaining({ base_url: 'https://openai-edited.example', thresholds: expect.objectContaining({ sexual: 0.73 }) }),
      typesafe: expect.objectContaining({ base_url: 'https://typesafe-edited.example', thresholds: expect.objectContaining({ sexual: 0.91 }) }),
    } }))
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('tests the draft engine without switching the active engine', async () => {
    testAPIKeys.mockResolvedValue({ items: [{ status: 'ok', configured: false }], image_count: 0 })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    wrapper.findComponent('[data-test="audit-engine-select"]').vm.$emit('update:modelValue', 'typesafe')
    await flushPromises()
    await wrapper.get('textarea[autocomplete="new-password"]').setValue('test-only-key')
    await findButtonByText(wrapper, 'admin.riskControl.testInputApiKeys').trigger('click')
    await flushPromises()
    expect(testAPIKeys).toHaveBeenCalledWith(expect.objectContaining({ engine: 'typesafe', api_keys: ['test-only-key'], model: 'jev-latest', thresholds: expect.objectContaining({ sexual: 0.65 }) }))
    expect(updateConfig).not.toHaveBeenCalled()
    expect(wrapper.get('[data-test="active-audit-engine"]').text()).not.toContain('TypeSafe AI')
    wrapper.unmount()
  })

  it('configures and tests a weighted Qwen audit channel', async () => {
    testAPIKeys.mockResolvedValue({ items: [{ status: 'ok', configured: false }], image_count: 0 })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: SelectControlStub, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.addChannel').trigger('click')

    const channel = wrapper.find('[data-test^="moderation-channel-qwen-"]')
    expect(channel.get('[data-test="channel-type"]').findAll('option').map(option => option.element.value)).toEqual([
      'openai', 'typesafe', 'qwen', 'qwen_guard', 'bailian_guardrail', 'aliyun_guardrail',
    ])
    await channel.findAll('input[type="number"]')[1].setValue('2')
    await channel.find('textarea').setValue('qwen-channel-key')
    await findButtonByText(wrapper, 'admin.riskControl.testChannel').trigger('click')
    await flushPromises()

    expect(testAPIKeys).toHaveBeenCalledWith(expect.objectContaining({
      channel_id: expect.stringMatching(/^qwen-/),
      engine: 'qwen',
      api_keys: ['qwen-channel-key'],
      model: 'qwen-max',
    }))
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      routing: expect.objectContaining({
        enabled: false,
        channels: [expect.objectContaining({ engine: 'qwen', weight: 2, api_keys: ['qwen-channel-key'] })],
      }),
    }))
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('tests a standalone guardrail with a regional preset and saves a manual endpoint', async () => {
    testAPIKeys.mockResolvedValue({ items: [{ status: 'ok' }], image_count: 0 })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: SelectControlStub, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.addChannel').trigger('click')
    const channel = wrapper.get('[data-test^="moderation-channel-qwen-"]')
    await channel.get('[data-test="channel-type"]').setValue('aliyun_guardrail')
    const region = channel.get<HTMLSelectElement>('[data-test="guardrail-region"]')
    const endpoint = channel.get<HTMLInputElement>('[data-test="channel-base-url"]')
    expect(region.element.value).toBe('https://green-cip.cn-beijing.aliyuncs.com')
    await region.setValue('https://green-cip.cn-shanghai.aliyuncs.com')
    expect(endpoint.element.value).toBe('https://green-cip.cn-shanghai.aliyuncs.com')
    await channel.get('[data-test="guardrail-access-key-id"]').setValue('TestAccess123')
    await channel.get('[data-test="guardrail-access-key-secret"]').setValue('TestSecret123')
    const guardrailConfig = {
      engine: 'aliyun_guardrail',
      base_url: 'https://green-cip.cn-shanghai.aliyuncs.com',
      model: 'query_security_check_pro',
      access_key_id: 'TestAccess123',
      access_key_secret: 'TestSecret123',
      api_keys: undefined,
    }
    await findButtonByText(wrapper, 'admin.riskControl.testChannel').trigger('click')
    await flushPromises()
    expect(testAPIKeys).toHaveBeenCalledWith(expect.objectContaining(guardrailConfig))
    await region.setValue('')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    expect(updateConfig).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.riskControl.guardrailEndpointRequired')
    const customEndpoint = 'https://green-cip-vpc.cn-hangzhou.aliyuncs.com'
    await endpoint.setValue(customEndpoint)
    expect(region.element.value).toBe('')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      routing: { enabled: false, channels: [expect.objectContaining({ ...guardrailConfig, base_url: customEndpoint })] },
    }))
    wrapper.unmount()
  })

  it('shows Beijing and manual entry for a saved Bailian guardrail channel', async () => {
    const endpoint = 'https://dashscope.aliyuncs.com/compatible-mode/v1'
    getConfig.mockResolvedValue({
      ...baseConfig(),
      routing: { enabled: true, channels: [{
        id: 'bailian', name: 'Bailian', engine: 'bailian_guardrail', enabled: true,
        priority: 2, weight: 100, max_concurrency: 8, base_url: endpoint + '/',
        model: 'qwen-plus', proxy_id: null, timeout_ms: 3000, api_key_count: 1,
      }] },
    })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: SelectControlStub, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    const region = wrapper.get<HTMLSelectElement>('[data-test="guardrail-region"]')
    expect(region.element.value).toBe(endpoint)
    expect(region.findAll('option').map(option => option.element.value)).toEqual([endpoint, ''])
    wrapper.unmount()
  })

  it('adds the currently configured engine as a reusable routing channel', async () => {
    getConfig.mockResolvedValue({
      ...baseConfig(),
      api_key_configured: true,
      api_key_count: 2,
      api_key_masks: ['****-a', '****-b'],
      api_key_masked: '****-a',
    })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.providers').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.addExistingEngine').trigger('click')
    const channel = wrapper.get('[data-test="moderation-channel-openai"]')
    expect(channel.get('[data-test="channel-base-url"]').attributes()).not.toHaveProperty('disabled')
    await channel.get('textarea').setValue('new-openai-channel-key')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      routing: expect.objectContaining({
        channels: [expect.objectContaining({ id: 'openai', engine: 'openai', base_url: 'https://api.openai.com', model: 'omni-moderation-latest', api_keys: ['new-openai-channel-key'] })],
      }),
    }))
    expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it.each(['openai', 'typesafe'] as const)('restores the shared defaults for %s without replacing saved thresholds on load', async (engine) => {
    getConfig.mockResolvedValue({ ...baseConfig(), engine, thresholds: { sexual: 0.8, harassment: 0.8 } })
    const wrapper = mount(RiskControlView, { global: { stubs: { AppLayout: AppLayoutStub, BaseDialog: BaseDialogStub, Icon: true, Select: true, Toggle: true, Pagination: true, ModelWhitelistSelector: ModelWhitelistSelectorStub, ProxySelector: true } } })
    await flushPromises()
    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.riskThresholds').trigger('click')
    expect((wrapper.get('[data-test="risk-threshold-sexual"]').element as HTMLInputElement).value).toBe('80')
    await findButtonByText(wrapper, 'admin.riskControl.riskThresholdReset').trigger('click')
    const defaults = {
      harassment: 98, 'harassment/threatening': 90, hate: 65, 'hate/threatening': 65,
      illicit: 95, 'illicit/violent': 95, 'self-harm': 65, 'self-harm/intent': 85,
      'self-harm/instructions': 65, sexual: 65, 'sexual/minors': 65, violence: 95, 'violence/graphic': 95,
    }
    for (const [category, value] of Object.entries(defaults)) {
      expect((wrapper.get(`[data-test="risk-threshold-${category}"]`).element as HTMLInputElement).value).toBe(String(value))
    }
    if (engine === 'typesafe') expect(wrapper.text()).toContain('admin.riskControl.typeSafeThresholds')
    expect(updateConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('saves the selected model filter mode and models', async () => {
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.scope').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.modelFilterInclude').trigger('click')
    await wrapper.get('[data-test="model-filter-input"]').setValue('gpt-5.5, gpt-5.4')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      model_filter: {
        type: 'include',
        models: ['gpt-5.5', 'gpt-5.4'],
      },
    }))
    expect(showError).not.toHaveBeenCalled()
  })

  it('submits edited risk control thresholds when saving moderation config', async () => {
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    await findButtonByText(wrapper, 'admin.riskControl.openSettings').trigger('click')
    await findButtonByText(wrapper, 'admin.riskControl.tabs.riskThresholds').trigger('click')
    await wrapper.get('[data-test="risk-threshold-sexual"]').setValue('72')
    await wrapper.get('[data-test="risk-threshold-harassment"]').setValue('99')
    await findButtonByText(wrapper, 'admin.riskControl.saveConfig').trigger('click')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      thresholds: expect.objectContaining({
        sexual: 0.72,
        harassment: 0.99,
      }),
    }))
    expect(showError).not.toHaveBeenCalled()
  })

  it('describes worker runtime as async audit and pre-block record processing', async () => {
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      mode: 'observe',
      processed: 12,
      queue_length: 2,
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.workerStatusHint')
    expect(wrapper.text()).not.toContain('admin.riskControl.preBlockSyncStatus')
    expect(wrapper.text()).toContain('admin.riskControl.records')
    expect(wrapper.text()).toContain('12')
    expect(wrapper.text()).toContain('2 / 32,768')
  })

  it('shows pre-block synchronous moderation metrics separately from worker queue', async () => {
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      pre_block_active: 2,
      pre_block_checked: 128,
      pre_block_allowed: 120,
      pre_block_blocked: 8,
      pre_block_errors: 1,
      pre_block_avg_latency_ms: 86,
      pre_block_api_key_active: 2,
      pre_block_api_key_available_count: 2,
      pre_block_api_key_total_calls: 128,
      active_workers: 3,
      worker_count: 7,
      pre_block_api_key_loads: [
        {
          index: 0,
          key_hash: 'hash-one',
          masked: 'sk-...one',
          status: 'ok',
          active: 1,
          total: 72,
          success: 70,
          errors: 2,
          avg_latency_ms: 84,
          last_latency_ms: 80,
          last_http_status: 200,
        },
        {
          index: 1,
          key_hash: 'hash-two',
          masked: 'sk-...two',
          status: 'ok',
          active: 1,
          total: 56,
          success: 56,
          errors: 0,
          avg_latency_ms: 90,
          last_latency_ms: 92,
          last_http_status: 200,
        },
      ],
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.preBlockSyncStatus')
    expect(wrapper.text()).toContain('admin.riskControl.preBlockSyncHint')
    expect(wrapper.text()).not.toContain('admin.riskControl.workerStatus')
    expect(wrapper.text()).toContain('admin.riskControl.records')
    expect(wrapper.text()).toContain('128')
    expect(wrapper.text()).toContain('120')
    expect(wrapper.text()).toContain('8')
    expect(wrapper.text()).toContain('86 ms')
    expect(wrapper.text()).not.toContain('admin.riskControl.preBlockAPIKeyLoad')
    expect(wrapper.text()).not.toContain('sk-...one')
    expect(wrapper.text()).not.toContain('sk-...two')

    const runtimeCards = wrapper.get('[data-test="pre-block-runtime-cards"]')
    const syncCard = wrapper.get('[data-test="pre-block-sync-card"]')

    expect(runtimeCards.classes()).toEqual(expect.arrayContaining(['grid', 'grid-cols-1']))
    expect(syncCard.element.parentElement).toBe(runtimeCards.element)
    expect(syncCard.classes()).toContain('card')
    expect(syncCard.get('h2').text()).toBe('admin.riskControl.preBlockSyncStatus')
    expect(syncCard.text()).toContain('admin.riskControl.preBlockSyncHint')
    expect(wrapper.find('[data-test="pre-block-api-key-load-card"]').exists()).toBe(false)
  })
})
