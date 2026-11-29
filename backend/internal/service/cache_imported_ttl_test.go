package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestImportedRouteTTLModesPreserveRequestAndFallback(t *testing.T) {
	for _, mode := range []string{"follow_request_default_5m", "follow_request_default_1h", "force_5m", "force_1h", "upstream_then_request_default_5m"} {
		for _, marker := range []string{"", "5m", "1h"} {
			for _, upstream1h := range []int{0, 100} {
				t.Run(mode+"/"+marker+"/"+time.Duration(upstream1h).String(), func(t *testing.T) {
					cfg := DefaultCacheStrategyConfig("prefix")
					cfg.ReportedTTLMode = mode
					body := []byte(`{"system":[{"type":"text","text":"instructions","cache_control":{"type":"ephemeral","ttl":"` + marker + `"}}]}`)
					profile := &cacheProfile{policy: cfg, rawBody: body}
					want := CacheTTLTier5m
					if marker == "1h" || marker == "" && mode == "follow_request_default_1h" || mode == "force_1h" || mode == "upstream_then_request_default_5m" && upstream1h > 0 {
						want = CacheTTLTier1h
					}
					if mode == "force_5m" {
						want = CacheTTLTier5m
					}
					require.Equal(t, marker, profile.clientTTLTier())
					require.Equal(t, want, resolveReportedTTLTier(cfg, profile.clientTTLTier(), 500, upstream1h))
				})
			}
		}
	}
}

func TestImportedRequestTTLMarkerFormats(t *testing.T) {
	for value, want := range map[string]string{`"1h"`: "1h", `"6m"`: "1h", `301`: "1h", `"300s"`: "5m", `"300"`: "5m", `"5m"`: "5m", `""`: "", `-1`: "", `null`: "", `"invalid"`: "", `"18446744073709551615h"`: "1h"} {
		require.Equal(t, want, cacheRequestTTLMarker(gjson.Parse(value)), value)
	}
	require.Equal(t, "1h", explicitRequestCacheTTLTier([]byte(`{"system":[{"cache_control":{"ttl":"5m"}},{"cache_control":{"ttl":"1h"}}]}`)))
}
