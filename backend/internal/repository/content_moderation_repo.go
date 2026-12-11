package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type contentModerationRepository struct {
	db *sql.DB
}

func NewContentModerationRepository(db *sql.DB) service.ContentModerationRepository {
	return &contentModerationRepository{db: db}
}

func (r *contentModerationRepository) CreateLog(ctx context.Context, log *service.ContentModerationLog) error {
	if log == nil {
		return nil
	}
	categoryScores, err := json.Marshal(log.CategoryScores)
	if err != nil {
		return fmt.Errorf("marshal moderation category scores: %w", err)
	}
	thresholdSnapshot, err := json.Marshal(log.ThresholdSnapshot)
	if err != nil {
		return fmt.Errorf("marshal moderation thresholds: %w", err)
	}
	var engineMeta any
	if log.EngineMeta != nil {
		raw, err := json.Marshal(log.EngineMeta)
		if err != nil {
			return fmt.Errorf("marshal moderation engine metadata: %w", err)
		}
		engineMeta = string(raw)
	}
	var userID any
	if log.UserID != nil {
		userID = *log.UserID
	}
	var apiKeyID any
	if log.APIKeyID != nil {
		apiKeyID = *log.APIKeyID
	}
	var groupID any
	if log.GroupID != nil {
		groupID = *log.GroupID
	}
	var latency any
	if log.UpstreamLatencyMS != nil {
		latency = *log.UpstreamLatencyMS
	}
	err = r.db.QueryRowContext(ctx, `
INSERT INTO content_moderation_logs (
    request_id, user_id, user_email, api_key_id, api_key_name, group_id, group_name,
    endpoint, provider, model, mode, action, flagged, highest_category, highest_score,
    category_scores, threshold_snapshot, input_excerpt, upstream_latency_ms, error,
    violation_count, auto_banned, email_sent, queue_delay_ms, matched_keyword,
    cyber_request_protocol, cyber_request_snapshot, cyber_request_original_bytes,
    cyber_request_stored_bytes, cyber_request_truncated, overturned, engine_meta
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13, $14, $15,
    $16::jsonb, $17::jsonb, $18, $19, $20,
    $21, $22, $23, $24, $25,
    $26, $27, $28, $29, $30, $31, $32::jsonb
) RETURNING id, created_at`,
		log.RequestID, userID, log.UserEmail, apiKeyID, log.APIKeyName, groupID, log.GroupName,
		log.Endpoint, log.Provider, log.Model, log.Mode, log.Action, log.Flagged, log.HighestCategory, log.HighestScore,
		string(categoryScores), string(thresholdSnapshot), log.InputExcerpt, latency, log.Error,
		log.ViolationCount, log.AutoBanned, log.EmailSent, nullableIntPtr(log.QueueDelayMS), log.MatchedKeyword,
		log.CyberRequestProtocol, log.CyberRequestSnapshot, log.CyberRequestOriginalBytes,
		log.CyberRequestStoredBytes, log.CyberRequestTruncated, log.Overturned, engineMeta,
	).Scan(&log.ID, &log.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert content moderation log: %w", err)
	}
	return nil
}

func (r *contentModerationRepository) ListLogs(ctx context.Context, filter service.ContentModerationLogFilter) ([]service.ContentModerationLog, *pagination.PaginationResult, error) {
	where, args := buildContentModerationLogWhere(filter)
	whereSQL := "WHERE " + strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM content_moderation_logs l "+whereSQL, args...).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count content moderation logs: %w", err)
	}

	params := filter.Pagination
	if params.Page <= 0 {
		params.Page = 1
	}
	if params.PageSize <= 0 {
		params.PageSize = 20
	}
	if params.PageSize > 100 {
		params.PageSize = 100
	}
	queryArgs := append([]any{}, args...)
	queryArgs = append(queryArgs, params.Limit(), params.Offset())
	rows, err := r.db.QueryContext(ctx, `
SELECT
    l.id, l.request_id, l.user_id, l.user_email, l.api_key_id, l.api_key_name, l.group_id, l.group_name,
    l.endpoint, l.provider, l.model, l.mode, l.action, l.flagged, l.highest_category, l.highest_score,
    l.category_scores, l.threshold_snapshot, l.input_excerpt, l.upstream_latency_ms, l.error,
    l.violation_count, l.auto_banned, l.email_sent, COALESCE(u.status, ''), l.queue_delay_ms, l.matched_keyword,
    (l.cyber_request_snapshot <> '') AS cyber_request_available, l.overturned, l.created_at, l.engine_meta
FROM content_moderation_logs l
LEFT JOIN users u ON u.id = l.user_id `+whereSQL+`
ORDER BY l.created_at DESC, l.id DESC
LIMIT $`+fmt.Sprint(len(queryArgs)-1)+` OFFSET $`+fmt.Sprint(len(queryArgs)),
		queryArgs...,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("list content moderation logs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.ContentModerationLog, 0)
	for rows.Next() {
		var item service.ContentModerationLog
		var userID, apiKeyID, groupID, latency, queueDelay sql.NullInt64
		var scoresRaw, thresholdsRaw, engineRaw []byte
		if err := rows.Scan(
			&item.ID,
			&item.RequestID,
			&userID,
			&item.UserEmail,
			&apiKeyID,
			&item.APIKeyName,
			&groupID,
			&item.GroupName,
			&item.Endpoint,
			&item.Provider,
			&item.Model,
			&item.Mode,
			&item.Action,
			&item.Flagged,
			&item.HighestCategory,
			&item.HighestScore,
			&scoresRaw,
			&thresholdsRaw,
			&item.InputExcerpt,
			&latency,
			&item.Error,
			&item.ViolationCount,
			&item.AutoBanned,
			&item.EmailSent,
			&item.UserStatus,
			&queueDelay,
			&item.MatchedKeyword,
			&item.CyberRequestAvailable,
			&item.Overturned,
			&item.CreatedAt,
			&engineRaw,
		); err != nil {
			return nil, nil, fmt.Errorf("scan content moderation log: %w", err)
		}
		if userID.Valid {
			v := userID.Int64
			item.UserID = &v
		}
		if apiKeyID.Valid {
			v := apiKeyID.Int64
			item.APIKeyID = &v
		}
		if groupID.Valid {
			v := groupID.Int64
			item.GroupID = &v
		}
		if latency.Valid {
			v := int(latency.Int64)
			item.UpstreamLatencyMS = &v
		}
		if queueDelay.Valid {
			v := int(queueDelay.Int64)
			item.QueueDelayMS = &v
		}
		item.CategoryScores = map[string]float64{}
		_ = json.Unmarshal(scoresRaw, &item.CategoryScores)
		item.ThresholdSnapshot = map[string]float64{}
		_ = json.Unmarshal(thresholdsRaw, &item.ThresholdSnapshot)
		if len(engineRaw) > 0 {
			if err := json.Unmarshal(engineRaw, &item.EngineMeta); err != nil {
				return nil, nil, fmt.Errorf("decode moderation engine metadata: %w", err)
			}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate content moderation logs: %w", err)
	}
	return items, paginationResultFromTotal(total, params), nil
}

func (r *contentModerationRepository) GetKeywordHitStats(ctx context.Context, filter service.ContentModerationKeywordStatsFilter) (*service.ContentModerationKeywordStats, error) {
	where, args := buildContentModerationKeywordStatsWhere(filter)
	whereSQL := "WHERE " + strings.Join(where, " AND ")
	userParams := normalizeContentModerationStatsPagination(filter.UserPagination)
	keywordParams := normalizeContentModerationStatsPagination(filter.KeywordPagination)

	stats := &service.ContentModerationKeywordStats{}
	if err := r.db.QueryRowContext(ctx, `
SELECT
    COUNT(*),
    COUNT(DISTINCT CASE
        WHEN l.user_id IS NOT NULL THEN 'id:' || l.user_id::text
        WHEN BTRIM(l.user_email) <> '' THEN 'email:' || LOWER(BTRIM(l.user_email))
        ELSE NULL
    END),
    COUNT(DISTINCT LOWER(BTRIM(l.matched_keyword)))
FROM content_moderation_logs l
`+whereSQL, args...).Scan(&stats.TotalHits, &stats.UserCount, &stats.KeywordCount); err != nil {
		return nil, fmt.Errorf("summarize content moderation keyword hits: %w", err)
	}

	userArgs := append([]any{}, args...)
	userArgs = append(userArgs, userParams.Limit(), userParams.Offset())
	userRows, err := r.db.QueryContext(ctx, `
SELECT
    ranked.user_id,
    COALESCE(NULLIF(BTRIM(u.username), ''), ''),
    COALESCE(NULLIF(BTRIM(u.email), ''), NULLIF(ranked.user_email, ''), ''),
    ranked.hit_count,
    ranked.keyword_count,
    ranked.last_hit_at
FROM (
    SELECT
        l.user_id,
        MAX(BTRIM(l.user_email)) AS user_email,
        COUNT(*) AS hit_count,
        COUNT(DISTINCT LOWER(BTRIM(l.matched_keyword))) AS keyword_count,
        MAX(l.created_at) AS last_hit_at,
        CASE WHEN l.user_id IS NULL THEN LOWER(BTRIM(l.user_email)) ELSE '' END AS anonymous_email_key
    FROM content_moderation_logs l
    `+whereSQL+`
      AND (l.user_id IS NOT NULL OR BTRIM(l.user_email) <> '')
    GROUP BY
        l.user_id,
        CASE WHEN l.user_id IS NULL THEN LOWER(BTRIM(l.user_email)) ELSE '' END
) ranked
LEFT JOIN users u ON u.id = ranked.user_id
ORDER BY ranked.hit_count DESC, ranked.last_hit_at DESC, COALESCE(ranked.user_id, 0), ranked.anonymous_email_key
LIMIT $`+fmt.Sprint(len(userArgs)-1)+` OFFSET $`+fmt.Sprint(len(userArgs)), userArgs...)
	if err != nil {
		return nil, fmt.Errorf("list content moderation user keyword hits: %w", err)
	}
	defer func() { _ = userRows.Close() }()

	userItems := make([]service.ContentModerationUserHitCount, 0)
	for userRows.Next() {
		var item service.ContentModerationUserHitCount
		var userID sql.NullInt64
		if err := userRows.Scan(
			&userID,
			&item.Username,
			&item.UserEmail,
			&item.HitCount,
			&item.KeywordCount,
			&item.LastHitAt,
		); err != nil {
			return nil, fmt.Errorf("scan content moderation user keyword hits: %w", err)
		}
		if userID.Valid {
			value := userID.Int64
			item.UserID = &value
		}
		userItems = append(userItems, item)
	}
	if err := userRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate content moderation user keyword hits: %w", err)
	}

	keywordArgs := append([]any{}, args...)
	keywordArgs = append(keywordArgs, keywordParams.Limit(), keywordParams.Offset())
	keywordRows, err := r.db.QueryContext(ctx, `
SELECT
    MIN(BTRIM(l.matched_keyword)) AS keyword,
    COUNT(*) AS hit_count,
    COUNT(DISTINCT CASE
        WHEN l.user_id IS NOT NULL THEN 'id:' || l.user_id::text
        WHEN BTRIM(l.user_email) <> '' THEN 'email:' || LOWER(BTRIM(l.user_email))
        ELSE NULL
    END) AS user_count,
    MAX(l.created_at) AS last_hit_at
FROM content_moderation_logs l
`+whereSQL+`
GROUP BY LOWER(BTRIM(l.matched_keyword))
ORDER BY hit_count DESC, last_hit_at DESC, LOWER(BTRIM(l.matched_keyword))
LIMIT $`+fmt.Sprint(len(keywordArgs)-1)+` OFFSET $`+fmt.Sprint(len(keywordArgs)), keywordArgs...)
	if err != nil {
		return nil, fmt.Errorf("list content moderation keyword hit ranking: %w", err)
	}
	defer func() { _ = keywordRows.Close() }()

	keywordItems := make([]service.ContentModerationKeywordHitCount, 0)
	for keywordRows.Next() {
		var item service.ContentModerationKeywordHitCount
		if err := keywordRows.Scan(&item.Keyword, &item.HitCount, &item.UserCount, &item.LastHitAt); err != nil {
			return nil, fmt.Errorf("scan content moderation keyword hit ranking: %w", err)
		}
		keywordItems = append(keywordItems, item)
	}
	if err := keywordRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate content moderation keyword hit ranking: %w", err)
	}

	userPage := paginationResultFromTotal(stats.UserCount, userParams)
	stats.Users = service.ContentModerationUserHitCountPage{
		Items:    userItems,
		Total:    userPage.Total,
		Page:     userPage.Page,
		PageSize: userPage.PageSize,
		Pages:    userPage.Pages,
	}
	keywordPage := paginationResultFromTotal(stats.KeywordCount, keywordParams)
	stats.Keywords = service.ContentModerationKeywordHitCountPage{
		Items:    keywordItems,
		Total:    keywordPage.Total,
		Page:     keywordPage.Page,
		PageSize: keywordPage.PageSize,
		Pages:    keywordPage.Pages,
	}
	return stats, nil
}

func (r *contentModerationRepository) GetCyberPolicyRequestAudit(ctx context.Context, id int64) (*service.CyberPolicyRequestAudit, error) {
	var item service.CyberPolicyRequestAudit
	err := r.db.QueryRowContext(ctx, `
SELECT id, request_id, cyber_request_protocol, cyber_request_snapshot,
       cyber_request_original_bytes, cyber_request_stored_bytes, cyber_request_truncated
FROM content_moderation_logs
WHERE id = $1 AND action = 'cyber_policy' AND cyber_request_snapshot <> ''
`, id).Scan(
		&item.LogID,
		&item.RequestID,
		&item.Protocol,
		&item.RequestBody,
		&item.OriginalBytes,
		&item.StoredBytes,
		&item.Truncated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrCyberPolicyRequestAuditNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get cyber policy request audit: %w", err)
	}
	return &item, nil
}

func (r *contentModerationRepository) CountFlaggedByUserSince(ctx context.Context, userID int64, since time.Time, excludeCyberPolicy bool) (int, error) {
	if userID <= 0 {
		return 0, nil
	}
	// SQL 中的 'cyber_policy' 字面量须与 service.ContentModerationActionCyberPolicy 保持一致。
	// 'cyber_log_only' matches service.ContentModerationModeCyberLogOnly; these
	// events remain evidence but never become penalties after allowlist removal.
	// security_policy_* 由分组安全策略写入，只做会话处置，恒不参与封号计数。
	var count int
	err := r.db.QueryRowContext(ctx, `
WITH last_auto_ban AS (
    SELECT MAX(created_at) AS at
    FROM content_moderation_logs
    WHERE user_id = $1 AND auto_banned = TRUE
)
SELECT COUNT(*)
FROM content_moderation_logs
WHERE user_id = $1
  AND flagged = TRUE
  AND action <> 'hash_block'
  AND highest_category <> 'hash'
  AND mode <> 'cyber_log_only'
  AND mode <> 'risk_control_log_only'
  AND ($3::bool IS FALSE OR action <> 'cyber_policy')
  AND action NOT IN ('security_policy_block', 'security_policy_session_block')
  AND created_at >= $2
  AND created_at > COALESCE((SELECT at FROM last_auto_ban), '-infinity'::timestamptz)
`, userID, since, excludeCyberPolicy).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count user content moderation flagged logs: %w", err)
	}
	return count, nil
}

func (r *contentModerationRepository) UpdateLogEmailSent(ctx context.Context, id int64, sent bool) error {
	_, err := r.db.ExecContext(ctx, `UPDATE content_moderation_logs SET email_sent = $1 WHERE id = $2`, sent, id)
	if err != nil {
		return fmt.Errorf("update content moderation log email_sent: %w", err)
	}
	return nil
}

func (r *contentModerationRepository) UpdateCyberPolicyOutcome(ctx context.Context, id int64, violationCount int, autoBanned bool, emailSent bool) error {
	_, err := r.db.ExecContext(ctx, `
UPDATE content_moderation_logs
SET violation_count = $1, auto_banned = $2, email_sent = $3
WHERE id = $4 AND action = 'cyber_policy'
`, violationCount, autoBanned, emailSent, id)
	if err != nil {
		return fmt.Errorf("update cyber policy outcome: %w", err)
	}
	return nil
}

// UpdateLogOverturned 标记模型复核推翻（分组安全策略专用）。
func (r *contentModerationRepository) UpdateLogOverturned(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `UPDATE content_moderation_logs SET overturned = TRUE WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("update content moderation log overturned: %w", err)
	}
	return nil
}

func (r *contentModerationRepository) CleanupExpiredLogs(ctx context.Context, hitBefore time.Time, nonHitBefore time.Time) (*service.ContentModerationCleanupResult, error) {
	result := &service.ContentModerationCleanupResult{FinishedAt: time.Now()}
	if r == nil || r.db == nil {
		return result, nil
	}
	hitExec, err := r.db.ExecContext(ctx, `
DELETE FROM content_moderation_logs
WHERE flagged = TRUE AND created_at < $1
`, hitBefore)
	if err != nil {
		return nil, fmt.Errorf("delete expired hit content moderation logs: %w", err)
	}
	result.DeletedHit, _ = hitExec.RowsAffected()

	nonHitExec, err := r.db.ExecContext(ctx, `
DELETE FROM content_moderation_logs
WHERE flagged = FALSE AND created_at < $1
`, nonHitBefore)
	if err != nil {
		return nil, fmt.Errorf("delete expired non-hit content moderation logs: %w", err)
	}
	result.DeletedNonHit, _ = nonHitExec.RowsAffected()

	result.FinishedAt = time.Now()
	return result, nil
}

func nullableIntPtr(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func buildContentModerationLogWhere(filter service.ContentModerationLogFilter) ([]string, []any) {
	where := []string{"l.id IS NOT NULL"}
	args := make([]any, 0)
	add := func(expr string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	switch strings.ToLower(strings.TrimSpace(filter.Result)) {
	case "hit", "flagged":
		where = append(where, "l.flagged = TRUE")
	case "blocked", "block":
		where = append(where, "l.action IN ('block', 'keyword_block', 'hash_block', 'cyber_policy', 'security_policy_block', 'security_policy_session_block')")
	case "pass", "allow":
		where = append(where, "l.flagged = FALSE AND l.error = ''")
	case "error":
		// image_safety keeps the upstream rejection in error; it is a hit, not an
		// audit failure. Literal must match service.ContentModerationActionImageSafety.
		where = append(where, "l.error <> '' AND l.action <> 'image_safety'")
	}
	if action := strings.TrimSpace(filter.Action); action != "" {
		add("l.action = $%d", action)
	}
	if filter.GroupID != nil {
		add("l.group_id = $%d", *filter.GroupID)
	}
	if endpoint := strings.TrimSpace(filter.Endpoint); endpoint != "" {
		add("l.endpoint = $%d", endpoint)
	}
	if userEmail := strings.TrimSpace(filter.UserEmail); userEmail != "" {
		add("l.user_email = $%d", userEmail)
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		if strings.Contains(search, "@") {
			add("l.user_email = $%d", search)
		} else {
			like := "%" + search + "%"
			args = append(args, like, like, like, like)
			idx := len(args) - 3
			where = append(where, fmt.Sprintf("(l.request_id ILIKE $%d OR l.user_email ILIKE $%d OR l.api_key_name ILIKE $%d OR l.model ILIKE $%d)", idx, idx+1, idx+2, idx+3))
		}
	}
	if filter.From != nil && !filter.From.IsZero() {
		add("l.created_at >= $%d", *filter.From)
	}
	if filter.To != nil && !filter.To.IsZero() {
		add("l.created_at <= $%d", *filter.To)
	}
	return where, args
}

func buildContentModerationKeywordStatsWhere(filter service.ContentModerationKeywordStatsFilter) ([]string, []any) {
	where := []string{"l.matched_keyword <> ''"}
	args := make([]any, 0, 2)
	if filter.From != nil && !filter.From.IsZero() {
		args = append(args, *filter.From)
		where = append(where, fmt.Sprintf("l.created_at >= $%d", len(args)))
	}
	if filter.To != nil && !filter.To.IsZero() {
		args = append(args, *filter.To)
		where = append(where, fmt.Sprintf("l.created_at <= $%d", len(args)))
	}
	return where, args
}

func normalizeContentModerationStatsPagination(params pagination.PaginationParams) pagination.PaginationParams {
	if params.Page <= 0 {
		params.Page = 1
	}
	if params.PageSize <= 0 {
		params.PageSize = 20
	}
	if params.PageSize > 100 {
		params.PageSize = 100
	}
	return params
}
