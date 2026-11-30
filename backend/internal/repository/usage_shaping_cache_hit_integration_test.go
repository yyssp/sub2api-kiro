//go:build integration

package repository

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
)

func (s *UsageLogRepoSuite) TestShapingCacheHitAggregatesUseSameComparablePopulation() {
	user := mustCreateUser(s.T(), s.client, &service.User{Email: "cache-hit-stat@test.com"})
	key := mustCreateApiKey(s.T(), s.client, &service.APIKey{UserID: user.ID, Key: "sk-cache-hit-stat", Name: "cache-hit"})
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "cache-hit-account"})
	group := mustCreateGroup(s.T(), s.client, &service.Group{Name: "cache-hit-group"})
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		beforeRead := []int{20, 0, 10, 0, 0}[i]
		afterRead := []int{0, 50, 30, 1000, 0}[i]
		beforeInput := 100 - beforeRead
		afterInput := 200 - afterRead
		if i == 3 {
			afterInput = 100
		}
		zero := 0
		cost := .1
		row := &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, GroupID: &group.ID, RequestID: uuid.NewString(), Model: "gemini-2.5-pro", InputTokens: afterInput, OutputTokens: 10, CacheReadTokens: afterRead, TotalCost: .2, ActualCost: .2, CreatedAt: start.Add(time.Duration(i) * time.Hour)}
		if i < 3 {
			row.RawInputTokens = &beforeInput
			row.RawOutputTokens = &zero
			row.RawCacheReadTokens = &beforeRead
			row.RawCacheCreationTokens = &zero
			row.RawTotalCost = &cost
			if i < 2 {
				row.OfficialBeforeCost = &cost
				afterCost := .2
				row.OfficialAfterCost = &afterCost
			}
		}
		if i == 4 {
			row.OutputTokens = 0
			row.TotalCost = 0
			row.ActualCost = 0
			beforeCost, afterCost := 100.0, 0.0
			row.RawInputTokens = &beforeInput
			row.RawOutputTokens = &zero
			row.RawCacheReadTokens = &zero
			row.RawCacheCreationTokens = &zero
			row.OfficialBeforeCost = &beforeCost
			row.OfficialAfterCost = &afterCost
		}
		_, err := s.repo.Create(s.ctx, row)
		s.Require().NoError(err)
	}
	for _, dimension := range []string{"account", "group"} {
		for _, granularity := range []string{"day", "hour"} {
			stats, err := s.repo.GetShapingStats(s.ctx, service.UsageShapingQuery{Start: start, End: start.Add(24 * time.Hour), Timezone: "UTC", Dimension: dimension, Granularity: granularity})
			s.Require().NoError(err)
			s.Require().EqualValues(5, stats.Summary.Requests)
			s.Require().EqualValues(1, stats.Summary.ZeroOutputFreeRequests)
			s.Require().EqualValues(3, stats.Summary.ComparableRequests)
			s.Require().EqualValues(2, stats.Summary.CostComparableRequests)
			s.Require().InDelta(.2, stats.Summary.BeforeCost, 1e-10)
			s.Require().InDelta(.4, stats.Summary.AfterCost, 1e-10)
			s.Require().EqualValues(2, stats.Summary.BeforeCacheHitRequests)
			s.Require().EqualValues(2, stats.Summary.AfterCacheHitRequests)
			s.Require().EqualValues(30, stats.Summary.BeforeCacheReadTokens)
			s.Require().EqualValues(80, stats.Summary.AfterCacheReadTokens)
			s.Require().EqualValues(300, stats.Summary.BeforeInputTokens)
			s.Require().EqualValues(600, stats.Summary.AfterInputTokens)
		}
	}
}
