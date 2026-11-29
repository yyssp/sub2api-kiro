package repository

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCacheStrategyBindingTransactionRejectsPlatformMismatch(t *testing.T) {
	for _, replace := range []bool{false, true} {
		for _, protocol := range []string{service.PlatformAnthropic, service.PlatformGemini} {
			t.Run(protocol+map[bool]string{false: "/bind", true: "/replace"}[replace], func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				raw, err := json.Marshal(service.DefaultCacheStrategyConfigForProtocol(service.CacheStrategyKindPrefix, protocol))
				require.NoError(t, err)
				other := service.PlatformGemini
				if protocol == service.PlatformGemini {
					other = service.PlatformAnthropic
				}
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT config FROM cache_strategies WHERE id = \$1 FOR SHARE`).WithArgs(int64(77)).WillReturnRows(sqlmock.NewRows([]string{"config"}).AddRow(raw))
				mock.ExpectQuery(`(?s)SELECT id, name, platform, cache_strategy_id.*FOR UPDATE`).WithArgs("{21,22}").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "cache_strategy_id"}).AddRow(21, "valid", protocol, nil).AddRow(22, "invalid", other, nil))
				mock.ExpectRollback()
				repo := &cacheStrategyRepository{sql: db}
				if replace {
					err = repo.ReplaceGroupBindings(context.Background(), 77, []int64{21, 22})
				} else {
					err = repo.SetGroupBindings(context.Background(), 77, []int64{21, 22})
				}
				require.Equal(t, "CACHE_STRATEGY_PLATFORM_MISMATCH", infraerrors.Reason(err))
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}
