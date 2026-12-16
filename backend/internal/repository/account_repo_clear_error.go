package repository

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ClearRecoverableAccountState publishes just the final state. Five independent
// writes used to expose partially reset accounts and reload each snapshot.
func (r *accountRepository) ClearRecoverableAccountState(ctx context.Context, id int64) (*service.Account, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		account, err := scoped.ClearRecoverableAccountState(ctx, id)
		if err != nil {
			return nil, err
		}
		if r.schedulerCache != nil {
			tx := dbent.TxFromContext(ctx)
			service.AfterAccountCommit(ctx, func(committed context.Context) {
				if tx != nil && r.client != tx.Client() {
					r.syncSchedulerAccountSnapshot(committed, id)
					return
				}
				if err := r.schedulerCache.SetAccount(committed, account); err != nil {
					logger.LegacyPrintf("repository.account", "[Scheduler] sync reset account snapshot failed: id=%d err=%v", id, err)
				}
			})
		}
		return account, nil
	}
	event := service.SchedulerOutboxEventAccountChanged
	_, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
			UPDATE accounts
			SET status = CASE WHEN status = $2 THEN $3 ELSE status END, error_message = '',
				rate_limited_at = NULL, rate_limit_reset_at = NULL, overload_until = NULL,
				temp_unschedulable_until = NULL, temp_unschedulable_reason = NULL,
				extra = COALESCE(extra, '{}'::jsonb) - 'antigravity_quota_scopes' - 'model_rate_limits',
				updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL
			RETURNING id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, dedup_key)
		SELECT $5, updated.id, $4 FROM updated
		ON CONFLICT (dedup_key) WHERE dedup_key IS NOT NULL DO NOTHING
	`, id, service.StatusError, service.StatusActive, schedulerOutboxDedupKey(event, &id, nil, nil), event)
	if err != nil {
		return nil, err
	}
	// Zero inserted rows can mean an existing pending outbox event. Read the live
	// row so deleted accounts cannot be reported as reset and the full response
	// projection is used for the scheduler cache.
	entity, err := r.client.Account.Query().
		Where(dbaccount.IDEQ(id), dbaccount.DeletedAtIsNil()).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	accounts, err := r.accountsToService(ctx, []*dbent.Account{entity})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, service.ErrAccountNotFound
	}
	account := &accounts[0]
	if r.schedulerCache != nil && dbent.TxFromContext(ctx) == nil {
		if err := r.schedulerCache.SetAccount(ctx, account); err != nil {
			logger.LegacyPrintf("repository.account", "[Scheduler] sync reset account snapshot failed: id=%d err=%v", id, err)
		}
	}
	return account, nil
}
