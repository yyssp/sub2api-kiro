//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

type accountRepoStubForClearAccountError struct {
	mockAccountRepoForGemini
	account                  *Account
	clearErrorCalls          int
	clearRateLimitCalls      int
	clearAntigravityCalls    int
	clearModelRateLimitCalls int
	clearTempUnschedCalls    int
}

func (r *accountRepoStubForClearAccountError) GetByID(ctx context.Context, id int64) (*Account, error) {
	return r.account, nil
}

func (r *accountRepoStubForClearAccountError) ClearError(ctx context.Context, id int64) error {
	r.clearErrorCalls++
	r.account.Status = StatusActive
	r.account.ErrorMessage = ""
	return nil
}

func (r *accountRepoStubForClearAccountError) ClearRateLimit(ctx context.Context, id int64) error {
	r.clearRateLimitCalls++
	r.account.RateLimitedAt = nil
	r.account.RateLimitResetAt = nil
	return nil
}

func (r *accountRepoStubForClearAccountError) ClearAntigravityQuotaScopes(ctx context.Context, id int64) error {
	r.clearAntigravityCalls++
	return nil
}

func (r *accountRepoStubForClearAccountError) ClearModelRateLimits(ctx context.Context, id int64) error {
	r.clearModelRateLimitCalls++
	return nil
}

func (r *accountRepoStubForClearAccountError) ClearModelRateLimit(ctx context.Context, id int64, scope string) error {
	return nil
}

func (r *accountRepoStubForClearAccountError) ClearTempUnschedulable(ctx context.Context, id int64) error {
	r.clearTempUnschedCalls++
	r.account.TempUnschedulableUntil = nil
	r.account.TempUnschedulableReason = ""
	return nil
}

func TestAdminService_ClearAccountError_AlsoClearsRecoverableRuntimeState(t *testing.T) {
	until := time.Now().Add(10 * time.Minute)
	resetAt := time.Now().Add(5 * time.Minute)
	repo := &accountRepoStubForClearAccountError{
		account: &Account{
			ID:                      31,
			Platform:                PlatformOpenAI,
			Type:                    AccountTypeOAuth,
			Status:                  StatusError,
			ErrorMessage:            "refresh failed",
			RateLimitResetAt:        &resetAt,
			TempUnschedulableUntil:  &until,
			TempUnschedulableReason: "missing refresh token",
		},
	}
	blocker := &runtimeBlockRecorder{}
	cache := &tempUnschedCacheRecorder{}
	svc := &adminServiceImpl{accountRepo: repo, runtimeBlocker: blocker, tempUnschedCache: cache}

	updated, err := svc.ClearAccountError(context.Background(), 31)
	require.NoError(t, err)
	require.NotNil(t, updated)
	require.Equal(t, 1, repo.clearErrorCalls)
	require.Equal(t, 1, repo.clearRateLimitCalls)
	require.Equal(t, 1, repo.clearAntigravityCalls)
	require.Equal(t, 1, repo.clearModelRateLimitCalls)
	require.Equal(t, 1, repo.clearTempUnschedCalls)
	require.Nil(t, updated.RateLimitResetAt)
	require.Nil(t, updated.TempUnschedulableUntil)
	require.Empty(t, updated.TempUnschedulableReason)
	require.Equal(t, []int64{31}, blocker.clearedIDs)
	require.Equal(t, []int64{31}, cache.deletedIDs)
}

type atomicClearAccountRepo struct {
	AdminAccountRepository
	err error
}

func (r atomicClearAccountRepo) ClearRecoverableAccountState(_ context.Context, id int64) (*Account, error) {
	if r.err != nil {
		return nil, r.err
	}
	return &Account{ID: id, Status: StatusActive}, nil
}

func TestAdminService_ClearAccountError_RespectsTransactionBoundary(t *testing.T) {
	for _, mode := range []string{"commit", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			mock.ExpectBegin()
			tx, err := client.Tx(context.Background())
			require.NoError(t, err)
			blocker := &runtimeBlockRecorder{}
			cache := &tempUnschedCacheRecorder{}
			svc := &adminServiceImpl{accountRepo: atomicClearAccountRepo{}, runtimeBlocker: blocker, tempUnschedCache: cache}
			_, err = svc.ClearAccountError(dbent.NewTxContext(context.Background(), tx), 31)
			require.NoError(t, err)
			require.Empty(t, cache.deletedIDs)
			require.Empty(t, blocker.clearedIDs)
			if mode == "commit" {
				mock.ExpectCommit()
				require.NoError(t, tx.Commit())
				require.Equal(t, []int64{31}, cache.deletedIDs)
				require.Equal(t, []int64{31}, blocker.clearedIDs)
			} else {
				mock.ExpectRollback()
				require.NoError(t, tx.Rollback())
				require.Empty(t, cache.deletedIDs)
				require.Empty(t, blocker.clearedIDs)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAdminService_ClearAccountError_ReportsWriteAndCacheFailures(t *testing.T) {
	cache := &tempUnschedCacheRecorder{deleteErr: errors.New("cache unavailable")}
	blocker := &runtimeBlockRecorder{}
	svc := &adminServiceImpl{accountRepo: atomicClearAccountRepo{err: ErrAccountNotFound}, runtimeBlocker: blocker, tempUnschedCache: cache}
	_, err := svc.ClearAccountError(context.Background(), 31)
	require.ErrorIs(t, err, ErrAccountNotFound)
	require.Empty(t, cache.deletedIDs)
	require.Empty(t, blocker.clearedIDs)
	svc.accountRepo = atomicClearAccountRepo{}
	_, err = svc.ClearAccountError(context.Background(), 31)
	require.ErrorIs(t, err, cache.deleteErr)
	require.Equal(t, []int64{31}, cache.deletedIDs)
}
