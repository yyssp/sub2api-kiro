import type { ContentModerationConfig, KeywordException, LocalContentRule } from '@/api/admin/riskControl'

export function normalizeLocalRules(rules: LocalContentRule[] | null | undefined): LocalContentRule[] {
  if (!Array.isArray(rules)) return []
  return rules.map(rule => ({
    ...rule,
    ...(rule.require_current_user ? { require_current_user: rule.require_current_user.map(condition => ({ ...condition })) } : {}),
    scopes: Array.isArray(rule.scopes) ? [...rule.scopes] : [],
    conditions: Array.isArray(rule.conditions) ? rule.conditions.map(condition => ({ ...condition })) : [],
    not: Array.isArray(rule.not) ? rule.not.map(condition => ({ ...condition })) : [],
    exceptions: Array.isArray(rule.exceptions) ? rule.exceptions.map(condition => ({ ...condition })) : [],
  }))
}

export function normalizeKeywordExceptions(exceptions: KeywordException[] | null | undefined): KeywordException[] {
  return Array.isArray(exceptions) ? exceptions.map(exception => ({ ...exception, condition: { ...exception.condition } })) : []
}

export function normalizeLocalRuleConfig(config: ContentModerationConfig): ContentModerationConfig {
  const normalized = {
    ...config,
    local_rules: normalizeLocalRules(config.local_rules),
    keyword_exceptions: normalizeKeywordExceptions(config.keyword_exceptions),
  }
  if (config.engine_configs) {
    normalized.engine_configs = Object.fromEntries(Object.entries(config.engine_configs).map(([engine, profile]) => [engine, normalizeLocalRuleConfig(profile)])) as ContentModerationConfig['engine_configs']
  }
  return normalized
}
