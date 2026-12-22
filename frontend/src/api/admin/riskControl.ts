import { apiClient } from '../client'
import { normalizeKeywordExceptions, normalizeLocalRuleConfig, normalizeLocalRules } from '@/utils/localModerationRules'

export type ModerationMode = 'off' | 'observe' | 'pre_block' | 'reroute'

export interface ContentModerationRerouteTarget {
  group_id?: number
}
export type ModerationEngine = 'openai' | 'typesafe'
export type ModerationChannelEngine = ModerationEngine | 'qwen' | 'qwen_guard' | 'bailian_guardrail' | 'aliyun_guardrail'

export interface ModerationChannelInspection {
  chunk_enabled: boolean
  chunk_runes: number
  exclude_images: boolean
}

export interface ContentModerationChannel {
  id: string
  name: string
  engine: ModerationChannelEngine
  enabled: boolean
  priority: number
  weight: number
  max_concurrency: number
  inspection?: ModerationChannelInspection
  base_url: string
  model: string
  proxy_id: number | null
  timeout_ms: number
  api_key_count: number
}

export interface UpdateContentModerationChannel extends Omit<ContentModerationChannel, 'api_key_count'> {
  api_keys?: string[]
  access_key_id?: string
  access_key_secret?: string
  clear_api_key?: boolean
}

export interface ContentModerationRouting {
  enabled: boolean
  channels: ContentModerationChannel[]
}

export interface UpdateContentModerationRouting {
  enabled: boolean
  channels: UpdateContentModerationChannel[]
}

export interface ModerationEngineMeta {
  review_suggested?: boolean
  reroute?: ContentModerationRerouteTarget
	 failure_reason?: string
	 failure_disposition?: 'allowed' | 'blocked'
  uncertain_categories?: Record<string, number>
  min_block_score?: number
  input_scope?: string
  input_scopes?: ModerationInputScope[]
  input_runes?: number
  scope_runes?: Record<string, number>
  failure_detail?: string
  inspected_chunks?: number
  total_chunks?: number
  decoded_segments?: number
  cache_hit?: boolean
  policy_version?: string
  engine: ModerationChannelEngine | 'local_rules' | 'input' | 'routing'
  channel_id?: string
  channel_name?: string
  model: string
  rules_version: string
  skipped_images: number
  local_rule_hits?: LocalRuleHit[]
  local_rules_truncated?: boolean
}
export type KeywordBlockingMode = 'keyword_only' | 'keyword_and_api' | 'api_only'
export type ContentModerationAction = 'allow' | 'block' | 'hash_block' | 'keyword_block' | 'reroute' | 'error' | 'cyber_policy' | 'image_safety' | 'security_policy_block' | 'security_policy_session_block'
export type ContentModerationModelFilterType = 'all' | 'include' | 'exclude'

export interface ContentModerationModelFilter {
  type: ContentModerationModelFilterType
  models: string[]
}

export type LocalRuleScope = 'system' | 'current_user' | 'user_history' | 'tool_results' | 'tool_names'
export interface LocalTextCondition {
  type: 'contains' | 'word' | 'exact' | 'regex'
  value: string
  case_sensitive: boolean
}
export interface LocalContentRule {
  id: string
  name: string
  action: 'off' | 'observe' | 'block'
  scopes: LocalRuleScope[]
  match: 'all' | 'any'
  unit: 'sentence' | 'paragraph' | 'message'
  window_chars: number
  conditions: LocalTextCondition[]
  not: LocalTextCondition[]
  exceptions: LocalTextCondition[]
  require_current_user?: LocalTextCondition[]
  latest_user_history_only?: boolean
}
export interface KeywordException {
  keyword: string
  condition: LocalTextCondition
}
export interface LocalRuleHit {
  rule_id: string
  name: string
  action: LocalContentRule['action']
  source: string
  message_index: number
  start: number
  end: number
  matched: string
  exempted: boolean
}
export interface LocalRulesPreviewRequest {
  local_rules: LocalContentRule[]
  keyword_exceptions: KeywordException[]
  blocked_keywords: string[]
  protocol: string
  provider: string
  body?: Record<string, unknown>
  text?: string
}
export interface LocalRulesPreviewResult {
  blocked: boolean
  hits: LocalRuleHit[]
  truncated: boolean
  note: string
  error?: string
}
export interface RecommendedLocalRules {
  version: string
  description: string
  local_rules: LocalContentRule[]
  keyword_exceptions: KeywordException[]
}

export interface ModerationProtectionConfig {
  enabled: boolean
  failure_policy: 'allow' | 'block'
  non_retryable: boolean
  input_scope: 'current_user' | 'user_context' | 'with_tools' | 'custom'
  input_scopes?: ModerationInputScope[]
  exclude_images?: boolean
  chunk_enabled?: boolean
  max_encoded_bytes?: number
  decode_base64: boolean
  max_input_runes: number
  chunk_runes: number
  deadline_ms: number
  cache_enabled: boolean
  cache_ttl_sec: number
  cache_max_entries: number
	requests_per_minute: number
	max_concurrency: number
	queue_wait_ms: number
  min_block_score: number
  semantic_rules: { id: string; instruction: string; threshold: number }[]
}

export type ModerationInputScope = 'current_user' | 'system' | 'user_history' | 'assistant_history' | 'tool_names' | 'tool_definitions' | 'tool_arguments' | 'tool_results'

export function defaultModerationProtection(): ModerationProtectionConfig {
  return { enabled: false, failure_policy: 'allow', non_retryable: true, input_scope: 'current_user', input_scopes: ['current_user'],
    exclude_images: true, chunk_enabled: false, max_encoded_bytes: 262144, decode_base64: true, max_input_runes: 67108864, chunk_runes: 2000, deadline_ms: 120000,
    cache_enabled: false, cache_ttl_sec: 60, cache_max_entries: 2048, requests_per_minute: 0, max_concurrency: 0, queue_wait_ms: 250, min_block_score: 0.9, semantic_rules: [] }
}

export function normalizeModerationProtection(config?: Partial<ModerationProtectionConfig>): ModerationProtectionConfig {
  const defaults = defaultModerationProtection()
  const legacyScopes: Record<string, ModerationInputScope[]> = {
    current_user: ['current_user'],
    user_context: ['current_user', 'system', 'user_history'],
    with_tools: ['current_user', 'system', 'user_history', 'tool_results'],
  }
  const inputScope = config?.input_scope ?? defaults.input_scope
  return {
    ...defaults,
    ...config,
    input_scope: inputScope,
    input_scopes: config?.input_scopes ?? legacyScopes[inputScope] ?? defaults.input_scopes,
  }
}

export interface ContentModerationConfig {
  reroute?: ContentModerationRerouteTarget
  routing?: ContentModerationRouting
  protection?: ModerationProtectionConfig
  engine?: ModerationEngine
  engine_configs?: Record<ModerationEngine, ContentModerationConfig>
  enabled: boolean
  mode: ModerationMode
  base_url: string
  model: string
  proxy_id: number | null
  api_key_configured: boolean
  api_key_masked: string
  api_key_count: number
  api_key_masks: string[]
  api_key_statuses: ContentModerationAPIKeyStatus[]
  timeout_ms: number
  sample_rate: number
  all_groups: boolean
  group_ids: number[]
  record_non_hits: boolean
  thresholds: Record<string, number>
  worker_count: number
  queue_size: number
  block_status: number
  block_message: string
  email_on_hit: boolean
  auto_ban_enabled: boolean
  ban_threshold: number
  violation_window_hours: number
  retry_count: number
  hit_retention_days: number
  non_hit_retention_days: number
  pre_hash_check_enabled: boolean
  blocked_keywords: string[]
  local_rules?: LocalContentRule[]
  keyword_exceptions?: KeywordException[]
  keyword_blocking_mode: KeywordBlockingMode
  model_filter: ContentModerationModelFilter
  cyber_policy_exclude_from_ban_count: boolean
}

export type ContentModerationAPIKeyStatusValue = 'unknown' | 'ok' | 'error' | 'frozen'

export interface ContentModerationAPIKeyStatus {
  index: number
  key_hash: string
  masked: string
  status: ContentModerationAPIKeyStatusValue
  failure_count: number
  success_count: number
  last_error: string
  last_checked_at?: string
  frozen_until?: string
  last_latency_ms: number
  last_http_status: number
  last_tested: boolean
  configured: boolean
}

export interface TestContentModerationAPIKeysPayload {
  access_key_id?: string
  access_key_secret?: string
  channel_id?: string
  engine?: ModerationChannelEngine
  thresholds?: Record<string, number>
  api_keys?: string[]
  base_url?: string
  model?: string
  timeout_ms?: number
  // null/undefined 沿用已保存配置的代理；0 强制直连；>0 指定代理
  proxy_id?: number
  prompt?: string
  images?: string[]
}

export interface TestContentModerationAPIKeysResponse {
  items: ContentModerationAPIKeyStatus[]
  audit_result?: ContentModerationTestAuditResult
  image_count: number
}

export interface ContentModerationTestAuditResult {
  engine_meta?: ModerationEngineMeta
  flagged: boolean
  highest_category: string
  highest_score: number
  composite_score: number
  category_scores: Record<string, number>
  thresholds: Record<string, number>
}

export interface UpdateContentModerationConfig {
  reroute?: ContentModerationRerouteTarget
  routing?: UpdateContentModerationRouting
  protection?: ModerationProtectionConfig
  engine?: ModerationEngine
  engine_configs?: Partial<Record<ModerationEngine, UpdateModerationEngineConfig>>
  enabled?: boolean
  mode?: ModerationMode
  base_url?: string
  model?: string
  // undefined 不修改；0 清除（直连）；>0 指定代理
  proxy_id?: number
  api_key?: string
  api_keys?: string[]
  api_keys_mode?: 'append' | 'replace'
  delete_api_key_hashes?: string[]
  clear_api_key?: boolean
  timeout_ms?: number
  sample_rate?: number
  all_groups?: boolean
  group_ids?: number[]
  record_non_hits?: boolean
  thresholds?: Record<string, number>
  worker_count?: number
  queue_size?: number
  block_status?: number
  block_message?: string
  email_on_hit?: boolean
  auto_ban_enabled?: boolean
  ban_threshold?: number
  violation_window_hours?: number
  retry_count?: number
  hit_retention_days?: number
  non_hit_retention_days?: number
  pre_hash_check_enabled?: boolean
  blocked_keywords?: string[]
  local_rules?: LocalContentRule[]
  keyword_exceptions?: KeywordException[]
  keyword_blocking_mode?: KeywordBlockingMode
  model_filter?: ContentModerationModelFilter
  cyber_policy_exclude_from_ban_count?: boolean
}

export interface ContentModerationRuntimeStatus {
  engine?: ModerationEngine
  routing_enabled?: boolean
  channels?: ContentModerationChannelStatus[]
  enabled: boolean
  risk_control_enabled: boolean
  mode: ModerationMode
  worker_count: number
  max_workers: number
  active_workers: number
  idle_workers: number
  queue_size: number
  queue_length: number
  queue_usage_percent: number
  enqueued: number
  dropped: number
  processed: number
  errors: number
  pre_block_active: number
  pre_block_checked: number
  pre_block_allowed: number
  pre_block_blocked: number
  pre_block_rerouted?: number
  pre_block_errors: number
  pre_block_avg_latency_ms: number
  pre_block_api_key_active: number
  pre_block_api_key_available_count: number
  pre_block_api_key_total_calls: number
  pre_block_api_key_loads: ContentModerationAPIKeyLoad[]
  api_key_statuses: ContentModerationAPIKeyStatus[]
  flagged_hash_count: number
  last_cleanup_at?: string
  last_cleanup_deleted_hit: number
  last_cleanup_deleted_non_hit: number
}

export interface ContentModerationChannelStatus extends Omit<ContentModerationChannel, 'api_key_count' | 'base_url' | 'model' | 'proxy_id' | 'timeout_ms'> {
  available: boolean
  active: number
  succeeded: number
  errors: number
  cooldown_until?: string
}

export interface ContentModerationAPIKeyLoad {
  index: number
  key_hash: string
  masked: string
  status: ContentModerationAPIKeyStatusValue
  active: number
  total: number
  success: number
  errors: number
  avg_latency_ms: number
  last_latency_ms: number
  last_http_status: number
}

export interface ContentModerationLog {
  engine_meta?: ModerationEngineMeta | null
  id: number
  request_id: string
  user_id: number | null
  user_email: string
  api_key_id: number | null
  api_key_name: string
  group_id: number | null
  group_name: string
  endpoint: string
  provider: string
  model: string
  mode: string
  action: ContentModerationAction
  flagged: boolean
  highest_category: string
  highest_score: number
  matched_keyword: string
  category_scores: Record<string, number>
  threshold_snapshot: Record<string, number>
  input_excerpt: string
  upstream_latency_ms: number | null
  error: string
  violation_count: number
  auto_banned: boolean
  email_sent: boolean
  user_status: string
  queue_delay_ms: number | null
  overturned?: boolean
  cyber_request_available: boolean
  created_at: string
}

export interface CyberPolicyRequestAudit {
  log_id: number
  request_id: string
  protocol: string
  request_body: string
  original_bytes: number
  stored_bytes: number
  truncated: boolean
}

export type UpdateModerationEngineConfig = Pick<UpdateContentModerationConfig,
  'base_url' | 'model' | 'proxy_id' | 'api_keys' | 'api_keys_mode' | 'delete_api_key_hashes' |
  'clear_api_key' | 'timeout_ms' | 'retry_count' | 'thresholds'>

export interface ListContentModerationLogsParams {
  page?: number
  page_size?: number
  result?: string
  action?: ContentModerationAction
  group_id?: number
  endpoint?: string
  user_email?: string
  search?: string
  from?: string
  to?: string
}

export interface ContentModerationLogsResponse {
  items: ContentModerationLog[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface ContentModerationUserHitCount {
  user_id: number | null
  username: string
  user_email: string
  hit_count: number
  keyword_count: number
  last_hit_at: string
}

export interface ContentModerationKeywordHitCount {
  keyword: string
  hit_count: number
  user_count: number
  last_hit_at: string
}

export interface ContentModerationUserHitCountPage {
  items: ContentModerationUserHitCount[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface ContentModerationKeywordHitCountPage {
  items: ContentModerationKeywordHitCount[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface ContentModerationKeywordStats {
  total_hits: number
  user_count: number
  keyword_count: number
  users: ContentModerationUserHitCountPage
  keywords: ContentModerationKeywordHitCountPage
}

export interface GetContentModerationKeywordStatsParams {
  from?: string
  to?: string
  user_page?: number
  user_page_size?: number
  keyword_page?: number
  keyword_page_size?: number
}

export interface ContentModerationUnbanUserResponse {
  user_id: number
  status: string
}

export interface DeleteFlaggedHashResponse {
  input_hash: string
  deleted: boolean
}

export interface ClearFlaggedHashesResponse {
  deleted: number
}

export async function getConfig(): Promise<ContentModerationConfig> {
  const { data } = await apiClient.get<ContentModerationConfig>('/admin/risk-control/config')
  return normalizeLocalRuleConfig(data)
}

export async function updateConfig(
  payload: UpdateContentModerationConfig
): Promise<ContentModerationConfig> {
  const { data } = await apiClient.put<ContentModerationConfig>('/admin/risk-control/config', payload)
  return normalizeLocalRuleConfig(data)
}

export async function getStatus(): Promise<ContentModerationRuntimeStatus> {
  const { data } = await apiClient.get<ContentModerationRuntimeStatus>('/admin/risk-control/status')
  return data
}

export async function previewLocalRules(payload: LocalRulesPreviewRequest): Promise<LocalRulesPreviewResult> {
  const { data } = await apiClient.post<LocalRulesPreviewResult>('/admin/risk-control/rules/preview', payload)
  return data
}

export async function getRecommendedLocalRules(): Promise<RecommendedLocalRules> {
  const { data } = await apiClient.get<RecommendedLocalRules>('/admin/risk-control/rules/recommended')
  return { ...data, local_rules: normalizeLocalRules(data.local_rules), keyword_exceptions: normalizeKeywordExceptions(data.keyword_exceptions) }
}

export async function testAPIKeys(
  payload: TestContentModerationAPIKeysPayload = {}
): Promise<TestContentModerationAPIKeysResponse> {
  const { data } = await apiClient.post<TestContentModerationAPIKeysResponse>('/admin/risk-control/api-keys/test', payload)
  return data
}

export async function listLogs(
  params: ListContentModerationLogsParams = {}
): Promise<ContentModerationLogsResponse> {
  const { data } = await apiClient.get<ContentModerationLogsResponse>('/admin/risk-control/logs', {
    params,
  })
  return data
}

export async function getKeywordHitStats(
  params: GetContentModerationKeywordStatsParams = {}
): Promise<ContentModerationKeywordStats> {
  const { data } = await apiClient.get<ContentModerationKeywordStats>(
    '/admin/risk-control/keyword-stats',
    { params }
  )
  return data
}

export async function getCyberPolicyRequestAudit(logID: number): Promise<CyberPolicyRequestAudit> {
  const { data } = await apiClient.get<CyberPolicyRequestAudit>(
    `/admin/risk-control/logs/${logID}/cyber-request`
  )
  return data
}

export async function unbanUser(userID: number): Promise<ContentModerationUnbanUserResponse> {
  const { data } = await apiClient.post<ContentModerationUnbanUserResponse>(
    `/admin/risk-control/users/${userID}/unban`
  )
  return data
}

export async function deleteFlaggedHash(inputHash: string): Promise<DeleteFlaggedHashResponse> {
  const { data } = await apiClient.delete<DeleteFlaggedHashResponse>('/admin/risk-control/hashes', {
    data: { input_hash: inputHash },
  })
  return data
}

export async function clearFlaggedHashes(): Promise<ClearFlaggedHashesResponse> {
  const { data } = await apiClient.delete<ClearFlaggedHashesResponse>('/admin/risk-control/hashes/all')
  return data
}

export const riskControlAPI = {
  getConfig,
  updateConfig,
  getStatus,
  testAPIKeys,
  previewLocalRules,
  getRecommendedLocalRules,
  listLogs,
  getKeywordHitStats,
  getCyberPolicyRequestAudit,
  unbanUser,
  deleteFlaggedHash,
  clearFlaggedHashes,
}

export default riskControlAPI
