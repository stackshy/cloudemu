package aws

import (
	"net/http"
	"strings"

	ecrsrv "github.com/stackshy/cloudemu/v2/server/aws/ecr"
	opensearchsrv "github.com/stackshy/cloudemu/v2/server/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// requestRegion is the region a request addresses: that of the OpenSearch
// domain endpoint it names, else its SigV4 credential scope
// (Authorization header, else presigned URL), else the region of an ECR
// registry Host, else an ECR starport presigned layer bucket path, else ""
// (the default region).
func requestRegion(r *http.Request) string {
	if region := opensearchsrv.EndpointRegion(r); region != "" {
		return region
	}

	if region := awsquery.CredentialScopeRegion(r.Header.Get("Authorization")); region != "" {
		return region
	}

	if region := sigv4.Region(r); region != "" {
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
