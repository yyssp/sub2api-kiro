//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestClearRecoverableAccountStatePublishesFinalSnapshot(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	cache := &schedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, cache)
	until := time.Now().Add(time.Hour)
	account := mustCreateAccount(t, tx.Client(), &service.Account{
		Name: "reset-account", Status: service.StatusError, ErrorMessage: "transient",
		Priority: 73, RateLimitedAt: &until, RateLimitResetAt: &until, OverloadUntil: &until,
		Extra: map[string]any{
			"antigravity_quota_scopes": map[string]any{"a": "test"},
			"model_rate_limits":        map[string]any{"b": "test"},
			"marker":                   "preserve",
		},
	})
	require.NoError(t, tx.Client().Account.UpdateOneID(account.ID).
		SetSchedulable(false).
		SetTempUnschedulableUntil(until).
		SetTempUnschedulableReason("cooldown").Exec(ctx))

	for _, call := range []int{1, 2} {
		got, err := repo.ClearRecoverableAccountState(ctx, account.ID)
		require.NoError(t, err)
		require.Equal(t, service.StatusActive, got.Status)
		require.Empty(t, got.ErrorMessage)
		require.Nil(t, got.RateLimitedAt)
		require.Nil(t, got.RateLimitResetAt)
		require.Nil(t, got.OverloadUntil)
		require.Nil(t, got.TempUnschedulableUntil)
		require.Empty(t, got.TempUnschedulableReason)
		require.False(t, got.Schedulable)
		require.Equal(t, 73, got.Priority)
		require.Equal(t, map[string]any{"marker": "preserve"}, got.Extra)
		require.Len(t, cache.setAccounts, call)
		require.Equal(t, got, cache.setAccounts[call-1])
	}
	rows, err := tx.QueryContext(ctx, "SELECT COUNT(*) FROM scheduler_outbox WHERE account_id = $1 AND event_type = $2", account.ID, service.SchedulerOutboxEventAccountChanged)
	require.NoError(t, err)
	defer rows.Close()
	require.True(t, rows.Next())
	var count int
	require.NoError(t, rows.Scan(&count))
	require.NoError(t, rows.Err())
	require.Equal(t, 1, count)
	require.NoError(t, rows.Close())
	_, err = repo.ClearRecoverableAccountState(ctx, -1)
	require.ErrorIs(t, err, service.ErrAccountNotFound)
	require.Len(t, cache.setAccounts, 2)

	deleted := mustCreateAccount(t, tx.Client(), &service.Account{Name: "reset-deleted-account", Status: service.StatusError})
	require.NoError(t, tx.Client().Account.UpdateOneID(deleted.ID).SetDeletedAt(time.Now()).Exec(ctx))
	_, err = repo.ClearRecoverableAccountState(ctx, deleted.ID)
	require.ErrorIs(t, err, service.ErrAccountNotFound)
	require.Len(t, cache.setAccounts, 2)
}

func TestClearRecoverableAccountStateKeepsManualDisable(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, nil)
	for _, status := range []string{"inactive", service.StatusDisabled} {
		account := mustCreateAccount(t, tx.Client(), &service.Account{
			Name: "manual-" + status, Status: status, ErrorMessage: "transient",
		})
		got, err := repo.ClearRecoverableAccountState(ctx, account.ID)
		require.NoError(t, err)
		require.Equal(t, status, got.Status)
		require.Empty(t, got.ErrorMessage)
		require.False(t, got.IsSchedulable())
	}
}

func TestClearRecoverableAccountStateRollsBackOnOutboxFailure(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	cache := &schedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(tx.Client(), &failAtomicSchedulerOutboxSQLExecutor{sqlExecutor: tx}, cache)
	account := mustCreateAccount(t, tx.Client(), &service.Account{Name: "reset-rollback", Status: service.StatusError, ErrorMessage: "old state"})
	_, err := tx.ExecContext(ctx, "SAVEPOINT before_reset")
	require.NoError(t, err)
	_, err = repo.ClearRecoverableAccountState(ctx, account.ID)
	require.Error(t, err)
	_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT before_reset")
	require.NoError(t, err)
	got, err := repo.GetByID(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, service.StatusError, got.Status)
	require.Equal(t, "old state", got.ErrorMessage)
	require.Empty(t, cache.setAccounts)
}

func TestClearRecoverableAccountStatePublishesCacheAfterTransactionCommit(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	account := mustCreateAccount(t, client, &service.Account{
		Name: "reset-transaction-cache", Status: service.StatusError, ErrorMessage: "transient",
	})
	t.Cleanup(func() {
		_ = client.Account.DeleteOneID(account.ID).Exec(context.Background())
	})

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	cache := &schedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, cache)

	updated, err := repo.ClearRecoverableAccountState(dbent.NewTxContext(ctx, tx), account.ID)
	require.NoError(t, err)
	require.Equal(t, service.StatusActive, updated.Status)
	require.Empty(t, cache.setAccounts, "uncommitted account state must not reach scheduler cache")

	require.NoError(t, tx.Commit())
	require.Len(t, cache.setAccounts, 1)
	require.Equal(t, service.StatusActive, cache.setAccounts[0].Status)
	require.Empty(t, cache.setCtxErr)
}

func TestClearRecoverableAccountStateDoesNotPublishCacheAfterRollback(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	account := mustCreateAccount(t, client, &service.Account{
		Name: "reset-transaction-rollback-cache", Status: service.StatusError, ErrorMessage: "transient",
	})
	t.Cleanup(func() {
		_ = client.Account.DeleteOneID(account.ID).Exec(context.Background())
	})

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	cache := &schedulerCacheRecorder{}
	repo := newAccountRepositoryWithSQL(tx.Client(), tx, cache)

	_, err = repo.ClearRecoverableAccountState(dbent.NewTxContext(ctx, tx), account.ID)
	require.NoError(t, err)
	require.Empty(t, cache.setAccounts, "uncommitted account state must not reach scheduler cache")
	require.NoError(t, tx.Rollback())
	require.Empty(t, cache.setAccounts, "rolled-back state must not reach scheduler cache")

	got, err := client.Account.Get(ctx, account.ID)
	require.NoError(t, err)
	require.Equal(t, service.StatusError, got.Status)
	require.NotNil(t, got.ErrorMessage)
	require.Equal(t, "transient", *got.ErrorMessage)
}
