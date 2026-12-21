package aws

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	ecrsrv "github.com/stackshy/cloudemu/v2/server/aws/ecr"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// newRegionStamp builds a pre-dispatch hook that reads the caller's region from
// the SigV4 credential scope and stamps it on the request context, so backends
// stamp resources and ARNs with the region the client addressed rather than the
// emulator's fixed default. It always proceeds and never writes a response; an
// unsigned request carries no region, leaving the context untouched so backends
// fall back to their configured default (identical to the pre-change path).
// The one exception is an ECR registry v2 request (docker sends no SigV4),
// whose region is named by its <account>.dkr.ecr.<region>.amazonaws.com Host.
func newRegionStamp() func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	return func(_ http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		ctx := endpointctx.With(r.Context(), requestBaseURL(r))
		ctx = regionctx.WithRegion(ctx, requestRegion(r))

		return r.WithContext(ctx), true
	}
}

// requestRegion is the region a request addresses: its SigV4 credential scope,
// else the region of an ECR registry Host, else an ECR starport presigned
// layer bucket path, else "" (the default region).
func requestRegion(r *http.Request) string {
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
