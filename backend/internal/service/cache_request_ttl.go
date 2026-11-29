package service

import (
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

func cacheRequestTTLMarker(value gjson.Result) string {
	if value.Type != gjson.Number && value.Type != gjson.String {
		return CacheTTLTierUnset
	}
	text := strings.ToLower(strings.TrimSpace(value.String()))
	unit := uint64(1)
	if strings.HasSuffix(text, "h") {
		unit, text = 3600, strings.TrimSpace(strings.TrimSuffix(text, "h"))
	} else if strings.HasSuffix(text, "m") {
		unit, text = 60, strings.TrimSpace(strings.TrimSuffix(text, "m"))
	} else {
		text = strings.TrimSpace(strings.TrimSuffix(text, "s"))
	}
	n, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return CacheTTLTierUnset
	}
	if n > 300/unit {
		return CacheTTLTier1h
	}
	return CacheTTLTier5m
}

func explicitRequestCacheTTLTier(body []byte) string {
	tier := CacheTTLTierUnset
	var visit func(gjson.Result)
	visit = func(value gjson.Result) {
		if !value.IsObject() && !value.IsArray() {
			return
		}
		value.ForEach(func(key, child gjson.Result) bool {
			if key.Str == "cache_control" {
				switch cacheRequestTTLMarker(child.Get("ttl")) {
				case CacheTTLTier1h:
					tier = CacheTTLTier1h
				case CacheTTLTier5m:
					if tier == CacheTTLTierUnset {
						tier = CacheTTLTier5m
					}
				}
			} else {
				visit(child)
			}
			return tier != CacheTTLTier1h
		})
	}
	visit(gjson.ParseBytes(body))
	return tier
}
