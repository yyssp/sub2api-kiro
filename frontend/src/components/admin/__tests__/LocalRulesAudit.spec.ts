import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import LocalRulesEditor from '../LocalRulesEditor.vue'
import type { LocalContentRule } from '@/api/admin/riskControl'

vi.mock('@/api/admin', () => ({ adminAPI: { riskControl: { previewLocalRules: vi.fn() } } }))
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key }) }))

describe('local rule audit reproductions', () => {
  it.each([null, undefined])('renders and edits server-valid missing optional arrays (%s)', async missing => {
    const apiRule = {
      id: 'api-rule', name: 'API created', action: 'block', scopes: ['current_user'], match: 'any', unit: 'message', window_chars: 0,
      conditions: [{ type: 'contains', value: 'blocked', case_sensitive: false }], not: missing, exceptions: missing,
    } as unknown as LocalContentRule
    const wrapper = mount(LocalRulesEditor, { props: { rules: [apiRule], keywordExceptions: [], blockedKeywords: [] } })
    expect(wrapper.find('[data-rule-id="api-rule"]').exists()).toBe(true)
    await wrapper.get('input[placeholder="admin.riskControl.localRules.name"]').setValue('Edited')
    expect(wrapper.emitted('update:rules')?.[0]?.[0]).toEqual([{ ...apiRule, name: 'Edited', not: [], exceptions: [] }])
    expect(apiRule.not).toBe(missing)
    wrapper.unmount()
  })
})
