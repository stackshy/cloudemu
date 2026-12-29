package driver

import (
	"math"
	"strconv"
)

// The cacheMode values of a Cloud CDN policy.
const (
	GCPCacheAllStatic   = "CACHE_ALL_STATIC"
	GCPUseOriginHeaders = "USE_ORIGIN_HEADERS"
	GCPForceCacheAll    = "FORCE_CACHE_ALL"
)

// The TTL fields of a Cloud CDN policy.
const (
	GCPDefaultTTLField = "defaultTtl"
	GCPMaxTTLField     = "maxTtl"
	GCPClientTTLField  = "clientTtl"
)

// GCPDefaultCDNMaxTTL is the documented maxTtl of CACHE_ALL_STATIC (1 day).
const GCPDefaultCDNMaxTTL = 86400

// GCPCDNTTLsForbiddenBy lists the TTL fields a cacheMode refuses a non-zero value
// for: USE_ORIGIN_HEADERS takes every TTL from the origin, and FORCE_CACHE_ALL
// caches for defaultTtl so it has no maxTtl.
func GCPCDNTTLsForbiddenBy(mode string) []string {
	switch mode {
	case GCPUseOriginHeaders:
		return []string{GCPDefaultTTLField, GCPMaxTTLField, GCPClientTTLField}
	case GCPForceCacheAll:
		return []string{GCPMaxTTLField}
	default:
		return nil
	}
}

// GCPInt64 reads an integral JSON value: a number, or a decimal string (proto
// JSON encodes int64 fields such as signedUrlCacheMaxAgeSec as strings).
func GCPInt64(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		if t != math.Trunc(t) || t < math.MinInt64 || t > math.MaxInt64 {
			return 0, false
		}

		return int64(t), true
	case string:
		n, err := strconv.ParseInt(t, 10, 64)

		return n, err == nil
	default:
		return 0, false
	}
}
