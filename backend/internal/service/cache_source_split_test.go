//go:build unit

package service

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestSourceSplitUsageMatchesRustGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-source-split-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []struct {
			Name           string  `json:"name"`
			Read           int     `json:"read"`
			Creation       int     `json:"creation"`
			Five           int     `json:"five"`
			Hour           int     `json:"hour"`
			Basis          int     `json:"basis"`
			AmplifiedBasis int     `json:"amplified_basis"`
			Ratio          float64 `json:"ratio"`
			Min            int     `json:"min"`
			Max            int     `json:"max"`
			Seed           uint64  `json:"seed"`
			Split          [5]int  `json:"split"`
			Ranged         [5]int  `json:"ranged"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) < 170 {
		t.Fatalf("expected source boundary and randomized cases, got %d", len(golden.Cases))
	}
	for _, tc := range golden.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			raw := cacheEmulationUsage{CacheReadInputTokens: tc.Read, CacheCreationInputTokens: tc.Creation,
				CacheCreation5mInputTokens: tc.Five, CacheCreation1hInputTokens: tc.Hour}
			got := sourceSplitCacheUsage(raw, tc.Basis, &tc.Ratio, tc.AmplifiedBasis)
			assertSourceSplitBuckets(t, got, tc.Split)
			got = sourceSplitInputRange(got, tc.Min, tc.Max, tc.Seed)
			assertSourceSplitBuckets(t, got, tc.Ranged)
		})
	}
}

func TestSourceSplitUsageWithoutRatioMatchesRustExamples(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  cacheEmulationUsage
		want [5]int
	}{
		{"creation", cacheEmulationUsage{CacheCreationInputTokens: 40000, CacheCreation5mInputTokens: 40000}, [5]int{60000, 0, 40000, 40000, 0}},
		{"partial", cacheEmulationUsage{CacheReadInputTokens: 50000, CacheCreationInputTokens: 25000, CacheCreation5mInputTokens: 25000}, [5]int{25000, 50000, 25000, 25000, 0}},
		{"overflow_read_first", cacheEmulationUsage{CacheReadInputTokens: 30000, CacheCreationInputTokens: 160000, CacheCreation5mInputTokens: 160000}, [5]int{0, 0, 100000, 100000, 0}},
		{"hour_after_five", cacheEmulationUsage{CacheCreationInputTokens: 50, CacheCreation5mInputTokens: 40, CacheCreation1hInputTokens: 40}, [5]int{99950, 0, 50, 40, 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertSourceSplitBuckets(t, sourceSplitCacheUsage(tc.raw, 100000, nil, 100000), tc.want)
		})
	}
}

func assertSourceSplitBuckets(t *testing.T, usage cacheEmulationUsage, want [5]int) {
	t.Helper()
	got := [5]int{usage.InputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens,
		usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("source split buckets = %v, want %v", got, want)
	}
}
