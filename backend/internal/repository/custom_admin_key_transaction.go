package repository

import (
	"context"
	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// accountTransactionScope 同时切换 ORM、原生 SQL 和关联查询，禁止在提交前发布缓存。
func (r *accountRepository) accountTransactionScope(ctx context.Context) *accountRepository {
	tx := dbent.TxFromContext(ctx)
	if tx == nil {
		return r
	}
	if r.client == tx.Client() && r.schedulerCache == nil {
		return r
	}
	scoped := *r
	if r.client != tx.Client() {
		scoped.client = tx.Client()
		scoped.sql = tx.Client()
	}
	scoped.schedulerCache = nil
	return &scoped
}
