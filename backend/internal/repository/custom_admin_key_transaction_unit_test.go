//go:build unit

package repository

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type schedulerScopeCacheStub struct {
	service.SchedulerCache
}

func TestAccountTransactionScopeDisablesCacheForSameTransactionalClient(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	mock.ExpectBegin()
	tx, err := client.Tx(context.Background())
	require.NoError(t, err)
	defer func() {
		mock.ExpectRollback()
		require.NoError(t, tx.Rollback())
		require.NoError(t, mock.ExpectationsWereMet())
	}()

	repo := &accountRepository{
		client:         tx.Client(),
		sql:            tx.Client(),
		schedulerCache: &schedulerScopeCacheStub{},
	}
	txCtx := dbent.NewTxContext(context.Background(), tx)
	scoped := repo.accountTransactionScope(txCtx)

	require.NotSame(t, repo, scoped)
	require.Same(t, repo.client, scoped.client)
	require.Same(t, repo.sql, scoped.sql)
	require.Nil(t, scoped.schedulerCache)
	require.Same(t, scoped, scoped.accountTransactionScope(txCtx), "scope must be idempotent")
}
