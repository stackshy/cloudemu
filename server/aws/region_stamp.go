package aws

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	ecrsrv "github.com/stackshy/cloudemu/v2/server/aws/ecr"
	opensearchsrv "github.com/stackshy/cloudemu/v2/server/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// newRegionStamp builds a pre-dispatch hook that reads the caller's region from
// the SigV4 credential scope and stamps it on the request context, so backends
// stamp resources and ARNs with the region the client addressed rather than the
// emulator's fixed default. It always proceeds and never writes a response; an
// unsigned request carries no region, leaving the context untouched so backends
// fall back to their configured default (identical to the pre-change path).
// The exceptions are an OpenSearch data-plane request, whose endpoint host or
// path names the region, and an ECR registry v2 request (docker sends no SigV4),
// whose region is named by its <account>.dkr.ecr.<region>.amazonaws.com Host.
func newRegionStamp() func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	return func(_ http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		ctx := r.Context()
		changed := false

		if wantsBaseURL(r) {
			ctx, changed = endpointctx.With(ctx, requestBaseURL(r)), true
		}

		if region := requestRegion(r); region != "" {
			ctx, changed = regionctx.WithRegion(ctx, region), true
		}

		if !changed {
			return r, true
		}

		return r.WithContext(ctx), true
	}
}

// requestRegion is the region a request addresses: that of the OpenSearch
// domain endpoint it names, else its SigV4 credential scope,
// else the region of an ECR registry Host, else an ECR starport presigned
// layer bucket path, else "" (the default region).
func requestRegion(r *http.Request) string {
	if region := opensearchsrv.EndpointRegion(r); region != "" {
		return region
	}

	if region := awsquery.CredentialScopeRegion(r.Header.Get("Authorization")); region != "" {
		return region
	}

	if region := ecrsrv.RegistryHostRegion(r.Host); region != "" {
		return region
	}

	return ecrsrv.StarportBucketRegion(r.URL.Path)
}

// requestBaseURL is the scheme://host the caller used to reach the emulator,
// so a backend can hand out links (such as an SNS SubscribeURL) that point back
// at it. It is "" when the request names no Host.
func requestBaseURL(r *http.Request) string {
	if r.Host == "" {
		return ""
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host
}

// wantsBaseURL reports whether the request may need the emulator base URL: only
// an SNS call (or an unsigned one) can hand a subscriber a link back to the
// emulator, so every other request skips the allocation.
func wantsBaseURL(r *http.Request) bool {
	auth := r.Header.Get("Authorization")

	return auth == "" || strings.Contains(auth, "/sns/")
}
