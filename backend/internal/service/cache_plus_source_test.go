//go:build unit

package service

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestK1PlusPrimitivesMatchSourceRust(t *testing.T) {
	data, err := os.ReadFile("testdata/k1-plus-source-golden.json")
	require.NoError(t, err)
	var cases []struct {
		Seed          uint64 `json:"seed"`
		Value         int    `json:"value"`
		Profile       int    `json:"profile"`
		Target        int    `json:"target"`
		Amplified     int    `json:"amplified"`
		Bounded       int    `json:"bounded"`
		Five          int    `json:"five"`
		Hour          int    `json:"hour"`
		RedirectInput int    `json:"redirect_input"`
		RedirectRead  int    `json:"redirect_read"`
		Allowed       int    `json:"allowed"`
	}
	require.NoError(t, json.Unmarshal(data, &cases))
	require.Len(t, cases, 1152)
	profiles := []CacheFieldShaping{
		{Multiplier: 1},
		{Multiplier: 4.2, JitterRatio: .05, MinTokens: 32, MaxTokens: 400000, MaxJitterTokens: 30000},
		{Multiplier: .25, JitterRatio: .1, MinTokens: 16, MaxTokens: 10000, MaxJitterTokens: 1000},
		{Multiplier: 0, MinTokens: 10, MaxTokens: 100, MaxJitterTokens: 25},
	}
	for _, tc := range cases {
		f := profiles[tc.Profile]
		amplified := cacheShapeField(tc.Value, f, tc.Seed, false)
		require.Equal(t, tc.Amplified, amplified, "scale seed=%d value=%d profile=%d", tc.Seed, tc.Value, tc.Profile)
		bounded := cacheShapeField(amplified, f, tc.Seed^0x510e527fade682d1, true)
		require.Equal(t, tc.Bounded, bounded, "cap seed=%d value=%d profile=%d", tc.Seed, tc.Value, tc.Profile)
		five, hour := plusCreationBreakdown(tc.Value*3/5, tc.Value-tc.Value*3/5, bounded)
		require.Equal(t, []int{tc.Five, tc.Hour}, []int{five, hour}, "ttl seed=%d value=%d profile=%d", tc.Seed, tc.Value, tc.Profile)
	}
}
