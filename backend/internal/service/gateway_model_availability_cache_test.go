package service

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type modelDiagnosisRepo struct {
	AccountRepository
	calls atomic.Int32
	load  func(context.Context, *int64, []string, bool) ([]Account, error)
}

func (r *modelDiagnosisRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
	r.calls.Add(1)
	return r.load(ctx, groupID, platforms, includeGrouped)
}

func TestModelDiagnosisConcurrentExhaustionAndRecovery(t *testing.T) {
	for _, gateway := range []string{"generic", "openai"} {
		t.Run(gateway, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				repo := &modelDiagnosisRepo{}
				repo.load = func(ctx context.Context, _ *int64, _ []string, _ bool) ([]Account, error) {
					select {
					case <-release:
						return nil, nil // empty pool
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				var service ModelAvailabilityDiagnoser = &GatewayService{accountRepo: repo}
				if gateway == "openai" {
					service = &OpenAIGatewayService{accountRepo: repo}
				}
				query := func(ctx context.Context) ModelAvailabilityDiagnosis {
					group := int64(53)
					return service.DiagnoseModelAvailabilityForPlatform(ctx, &group, "gpt-5", PlatformOpenAI)
				}
				ctx := context.Background()
				first, cancel := context.WithCancel(ctx)
				canceled := make(chan ModelAvailabilityDiagnosis, 1)
				go func() { canceled <- query(first) }()
				synctest.Wait()
				const requests = 100
				results := make(chan ModelAvailabilityDiagnosis, requests)
				for range requests {
					go func() { results <- query(ctx) }()
				}
				synctest.Wait()
				cancel()
				require.True(t, (<-canceled).HasModelSupport, "canceled caller falls back without aborting the shared load")
				close(release)
				for range requests {
					require.False(t, (<-results).HasAccountsInPool)
				}
				for range requests {
					require.False(t, query(ctx).HasAccountsInPool)
				}
				require.Equal(t, int32(1), repo.calls.Load())

				time.Sleep(modelDiagnosisTTL)
				repo.load = func(context.Context, *int64, []string, bool) ([]Account, error) {
					return nil, errors.New("db unavailable")
				}
				require.True(t, query(ctx).HasModelSupport)
				account := Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
					"model_mapping": map[string]any{"other": "other"},
				}}
				repo.load = func(context.Context, *int64, []string, bool) ([]Account, error) {
					return []Account{account}, nil
				}
				require.False(t, query(ctx).HasModelSupport, "DB failure is not cached")
				account.Credentials = nil
				require.True(t, query(ctx).HasModelSupport, "a 404 is not cached over a mapping change")
				require.True(t, query(ctx).HasModelSupport)
				require.Equal(t, int32(4), repo.calls.Load())
			})
		})
	}
}

func TestModelDiagnosisBoundedEvenIfDriverIgnoresTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		repo := &modelDiagnosisRepo{load: func(context.Context, *int64, []string, bool) ([]Account, error) {
			<-release
			return nil, nil
		}}
		svc := &GatewayService{accountRepo: repo}
		query := func(model string) ModelAvailabilityDiagnosis {
			return svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, model, PlatformAnthropic)
		}
		results := make(chan ModelAvailabilityDiagnosis, modelDiagnosisMaxInFlight)
		for i := range modelDiagnosisMaxInFlight {
			go func() { results <- query(strconv.Itoa(i)) }()
		}
		synctest.Wait()
		start := time.Now()
		require.True(t, query("another-model").HasModelSupport)
		require.Equal(t, time.Duration(0), time.Since(start), "overload must not queue")
		for range modelDiagnosisMaxInFlight {
			require.True(t, (<-results).HasModelSupport)
		}
		require.Equal(t, modelDiagnosisTimeout, time.Since(start))
		require.True(t, query("still-overloaded").HasModelSupport)
		require.Equal(t, int32(modelDiagnosisMaxInFlight), repo.calls.Load())
		close(release)
		synctest.Wait()
		require.False(t, query("0").HasAccountsInPool)
		require.Equal(t, int32(modelDiagnosisMaxInFlight+1), repo.calls.Load(), "late completion must not populate the cache")
	})
}

func TestModelDiagnosisSeparatesAccountAndRequestScopes(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{RunMode: config.RunModeStandard}
	repo := &modelDiagnosisRepo{load: func(_ context.Context, groupID *int64, platforms []string, includeGrouped bool) ([]Account, error) {
		if groupID == nil || *groupID != 53 || platforms[0] != PlatformAnthropic || includeGrouped {
			return nil, nil
		}
		return []Account{{Platform: PlatformAntigravity, Extra: map[string]any{"mixed_scheduling": true},
			Credentials: map[string]any{"model_mapping": map[string]any{"claude-sonnet-4-5": "claude-sonnet-4-5"}}}}, nil
	}}
	svc := &GatewayService{accountRepo: repo, cfg: cfg}
	group, other := int64(53), int64(54)
	const model = "claude-sonnet-4-5"
	query := svc.DiagnoseModelAvailabilityForPlatform
	require.True(t, query(ctx, &group, model, PlatformAnthropic).HasModelSupport)
	require.False(t, query(ctx, &other, model, PlatformAnthropic).HasAccountsInPool)
	require.False(t, query(ctx, &group, model, PlatformGemini).HasAccountsInPool)
	require.False(t, query(ctx, &group, "unknown", PlatformAnthropic).HasModelSupport)
	require.False(t, query(WithThinkingEnabled(ctx, true, false), &group, model, PlatformAnthropic).HasModelSupport)
	composite := WithCompositeRouteDecision(ctx, CompositeRouteDecision{Matched: true, Source: CompositeRouteSourceAccount, PublicModel: "unclaimed"})
	require.False(t, query(composite, &group, model, PlatformAnthropic).HasModelSupport)
	cfg.RunMode = config.RunModeSimple
	require.True(t, query(ctx, &group, model, PlatformAnthropic).HasModelSupport)
	require.Equal(t, int32(7), repo.calls.Load())
}

func TestModelDiagnosisBoundedCache(t *testing.T) {
	repo := &modelDiagnosisRepo{load: func(context.Context, *int64, []string, bool) ([]Account, error) { return nil, nil }}
	svc := &OpenAIGatewayService{accountRepo: repo}
	for i := range 2 * modelDiagnosisMaxEntries {
		svc.DiagnoseModelAvailabilityForPlatform(context.Background(), nil, strconv.Itoa(i), PlatformOpenAI)
	}
	require.LessOrEqual(t, len(svc.modelDiagnosis.entries), modelDiagnosisMaxEntries)
}
