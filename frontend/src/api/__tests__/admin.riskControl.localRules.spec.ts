import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getConfig, getRecommendedLocalRules, updateConfig } from '@/api/admin/riskControl'

const { get, put } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get, put } }))

describe('risk control local rule config normalization', () => {
  beforeEach(() => {
    get.mockReset()
    put.mockReset()
  })

  it('normalizes null and missing arrays in top-level rules and nested engine profiles', async () => {
    const rawRule = { id: 'r', name: 'Rule', action: 'block', match: 'all', unit: 'message', scopes: ['current_user'], conditions: [{ type: 'contains', value: 'blocked' }], not: null }
    const raw = { local_rules: [rawRule], keyword_exceptions: null, engine_configs: { typesafe: { local_rules: [{ ...rawRule, scopes: null, conditions: null }], keyword_exceptions: null }, openai: {} } }
    get.mockResolvedValue({ data: raw })
    const config = await getConfig()
    expect(config.local_rules?.[0]).toMatchObject({ not: [], exceptions: [] })
    expect(config.keyword_exceptions).toEqual([])
    expect(config.engine_configs?.typesafe.local_rules?.[0]).toMatchObject({ scopes: [], conditions: [], not: [], exceptions: [] })
    expect(config.engine_configs?.openai.local_rules).toEqual([])
    expect(rawRule.not).toBeNull()
  })

  it('normalizes save responses and retains explicitly empty payloads', async () => {
    put.mockResolvedValue({ data: { local_rules: null, keyword_exceptions: null } })
    const result = await updateConfig({ local_rules: [], keyword_exceptions: [] })
    expect(put).toHaveBeenCalledWith('/admin/risk-control/config', { local_rules: [], keyword_exceptions: [] })
    expect(result.local_rules).toEqual([])
    expect(result.keyword_exceptions).toEqual([])
  })

  it('loads suggested rule metadata and normalizes omitted condition arrays', async () => {
    get.mockResolvedValue({ data: { version: 'v1', description: 'Project policies', local_rules: [{ id: 'suggested-1', not: null, exceptions: null }], keyword_exceptions: null } })
    const result = await getRecommendedLocalRules()
    expect(get).toHaveBeenCalledWith('/admin/risk-control/rules/recommended')
    expect(result).toMatchObject({ version: 'v1', description: 'Project policies', local_rules: [{ id: 'suggested-1', scopes: [], conditions: [], not: [], exceptions: [] }], keyword_exceptions: [] })
  })
})
