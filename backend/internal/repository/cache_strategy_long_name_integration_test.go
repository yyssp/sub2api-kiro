//go:build integration

package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCacheStrategyLongRouteNameAndUsageSnapshot(t *testing.T) {
	tx := testEntTx(t)
	client := tx.Client()
	name := strings.Repeat("缓存策略路由快照", 20)
	strategy, err := client.CacheStrategy.Create().SetName(name).SetConfig(service.CacheStrategyConfigMap(service.DefaultCacheStrategyConfig("prefix"))).Save(context.Background())
	require.NoError(t, err)
	require.Equal(t, name, strategy.Name)
	user := mustCreateUser(t, client, &service.User{Email: "long-cache-name@test.com"})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-long-cache-name", Name: "long-cache-name"})
	account := mustCreateAccount(t, client, &service.Account{Name: "long-cache-name"})
	log, err := client.UsageLog.Create().SetUserID(user.ID).SetAPIKeyID(key.ID).SetAccountID(account.ID).SetRequestID("long-cache-name").SetModel("claude-sonnet-4-6").SetCacheStrategyID(strategy.ID).SetCacheStrategyName(name).Save(context.Background())
	require.NoError(t, err)
	require.NotNil(t, log.CacheStrategyName)
	require.Equal(t, name, *log.CacheStrategyName)
}
