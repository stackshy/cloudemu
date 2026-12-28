package loadbalancer

import (
	"math"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Cloud CDN limits, from the BackendBucketCdnPolicy field docs in
// cloud.google.com/go/compute/apiv1/computepb (compute v1.60.0).
const (
	// maxCDNTTLSeconds is the largest defaultTtl / maxTtl / clientTtl (1 year).
	maxCDNTTLSeconds = 31622400
	// maxServeWhileStaleSeconds is the largest serveWhileStale (1 week).
	maxServeWhileStaleSeconds = 604800
	// maxBypassCacheHeaders is how many bypassCacheOnRequestHeaders are allowed.
	maxBypassCacheHeaders = 5

	cacheModeField  = "cacheMode"
	defaultTTLField = "defaultTtl"
	maxTTLField     = "maxTtl"
	clientTTLField  = "clientTtl"
)

// checkBackendBucket checks a complete backend bucket body. That bucketName
// names an existing bucket is checked by the caller, which knows Cloud Storage.
func checkBackendBucket(body map[string]any) error {
	if bucket, _ := body["bucketName"].(string); bucket == "" {
		return cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'resource.bucketName': ''. Required.")
	}

	if err := checkCompressionMode(body["compressionMode"]); err != nil {
		return err
	}

	return checkCDNPolicy(body["cdnPolicy"])
}

func validCacheMode(mode string) bool {
	switch mode {
	case driver.GCPCacheAllStatic, driver.GCPUseOriginHeaders, driver.GCPForceCacheAll:
		return true
	default:
		return false
	}
}

// checkCompressionMode rejects an unrecognized compressionMode.
func checkCompressionMode(v any) error {
	if v == nil {
		return nil
	}

	if mode, _ := v.(string); mode != "AUTOMATIC" && mode != "DISABLED" {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.compressionMode': '%v'.", v)
	}

	return nil
}

// checkCDNPolicy checks the cdnPolicy members with documented constraints;
// every other member passes through untouched.
func checkCDNPolicy(v any) error {
	if v == nil {
		return nil
	}

	policy, ok := v.(map[string]any)
	if !ok {
		return cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'resource.cdnPolicy': must be an object.")
	}

	if mode, present := policy[cacheModeField]; present {
		if s, _ := mode.(string); !validCacheMode(s) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field 'resource.cdnPolicy.cacheMode': '%v'.", mode)
		}
	}

	if err := checkCDNRanges(policy); err != nil {
		return err
	}

	return checkCDNLists(policy)
}

// checkCDNRanges checks the TTL bounds, then the cross-field TTL rules.
func checkCDNRanges(policy map[string]any) error {
	limits := []struct {
		field string
		max   int64
	}{
		{defaultTTLField, maxCDNTTLSeconds},
		{maxTTLField, maxCDNTTLSeconds},
		{clientTTLField, maxCDNTTLSeconds},
		{"serveWhileStale", maxServeWhileStaleSeconds},
		{"signedUrlCacheMaxAgeSec", math.MaxInt64},
	}

	for _, l := range limits {
		raw, present := policy[l.field]
		if !present {
			continue
		}

		n, ok := driver.GCPInt64(raw)
		if !ok || n < 0 || n > l.max {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.cdnPolicy.%s': '%v'. Must be between 0 and %d.", l.field, raw, l.max)
		}
	}

	return checkCDNModeTTLs(policy)
}

// checkCDNModeTTLs applies the cross-field TTL rules: a cacheMode refuses a
// non-zero TTL it does not use (driver.GCPCDNTTLsForbiddenBy), and under
// CACHE_ALL_STATIC both defaultTtl and clientTtl are capped by the effective
// maxTtl — the explicit one, or the 86400 default when it is unset.
func checkCDNModeTTLs(policy map[string]any) error {
	mode, _ := policy[cacheModeField].(string)

	for _, f := range driver.GCPCDNTTLsForbiddenBy(mode) {
		if n, ok := driver.GCPInt64(policy[f]); ok && n != 0 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.cdnPolicy.%s': '%d'. %s cannot be specified with the %s cache mode.",
				f, n, f, mode)
		}
	}

	if mode != driver.GCPCacheAllStatic && mode != "" {
		return nil
	}

	maxTTL, hasMax := driver.GCPInt64(policy[maxTTLField])
	if !hasMax {
		maxTTL = driver.GCPDefaultCDNMaxTTL
	}

	for _, f := range []string{defaultTTLField, clientTTLField} {
		if n, ok := driver.GCPInt64(policy[f]); ok && n > maxTTL {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.cdnPolicy.%s': '%d'. %s cannot be greater than maxTtl (%d).",
				f, n, f, maxTTL)
		}
	}

	return nil
}

// checkCDNLists checks the list-valued cdnPolicy members.
func checkCDNLists(policy map[string]any) error {
	if headers, _ := policy["bypassCacheOnRequestHeaders"].([]any); len(headers) > maxBypassCacheHeaders {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.cdnPolicy.bypassCacheOnRequestHeaders': at most %d headers are allowed.",
			maxBypassCacheHeaders)
	}

	negPolicy, _ := policy["negativeCachingPolicy"].([]any)
	negEnabled, _ := policy["negativeCaching"].(bool)

	if len(negPolicy) > 0 && !negEnabled {
		return cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'resource.cdnPolicy.negativeCachingPolicy': negativeCaching must be enabled.")
	}

	return nil
}
