package codeartifact_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/aws/codeartifact"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// TestMatches verifies the handler claims exactly the CodeArtifact path shapes,
// including the query-string style, and scopes the shared /v1/tag(s)/untag roots
// to CodeArtifact ARNs so a sibling service's tag request falls through.
func TestMatches(t *testing.T) {
	h := codeartifact.New(nil)

	const caArn = "?resourceArn=arn:aws:codeartifact:us-east-1:123456789012:domain/d"

	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/v1/domain?domain=d", true},                         // CreateDomain
		{http.MethodGet, "/v1/domain?domain=d", true},                          // DescribeDomain
		{http.MethodDelete, "/v1/domain?domain=d", true},                       // DeleteDomain
		{http.MethodPost, "/v1/domains", true},                                 // ListDomains
		{http.MethodPost, "/v1/domain/repositories?domain=d", true},            // ListRepositoriesInDomain
		{http.MethodPost, "/v1/repository?domain=d&repository=r", true},        // CreateRepository
		{http.MethodGet, "/v1/repository?domain=d&repository=r", true},         // DescribeRepository
		{http.MethodPut, "/v1/repository?domain=d&repository=r", true},         // UpdateRepository
		{http.MethodDelete, "/v1/repository?domain=d&repository=r", true},      // DeleteRepository
		{http.MethodPost, "/v1/repositories", true},                            // ListRepositories
		{http.MethodPost, "/v1/repository/external-connection?domain=d", true}, // AssociateExternalConnection
		{http.MethodPost, "/v1/tag" + caArn, true},                             // TagResource (CodeArtifact ARN)
		{http.MethodPost, "/v1/tags" + caArn, true},                            // ListTagsForResource
		{http.MethodPost, "/v1/untag" + caArn, true},                           // UntagResource
		// Shared tag roots with a NON-CodeArtifact ARN fall through.
		{http.MethodPost, "/v1/tags?resourceArn=arn:aws:mq:us-east-1:1:broker:b-1", false},
		{http.MethodGet, "/v1/tags/arn%3Aaws%3Amq%3Aus-east-1%3A1%3Abroker%3Ab-1", false}, // MQ path-style tags
		{http.MethodPost, "/v1/brokers", false},                                           // MQ root
		{http.MethodGet, "/v1/apis", false},                                               // AppSync root
		{http.MethodGet, "/some-bucket", false},                                           // arbitrary bucket op
		{http.MethodGet, "/2015-03-31/functions", false},                                  // non-v1 root
	}

	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := servetest.Claims(h, r); got != tc.want {
			t.Errorf("claims(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestMatchesIgnoresS3VirtualHostedRequests proves a virtual-hosted S3 request
// whose object key looks like a CodeArtifact path is not claimed.
func TestMatchesIgnoresS3VirtualHostedRequests(t *testing.T) {
	h := codeartifact.New(nil)

	r := httptest.NewRequest(http.MethodGet, "http://bkt.s3.localhost/v1/domain", nil)
	if servetest.Claims(h, r) {
		t.Error("claimed an unsigned S3 virtual-hosted request")
	}

	r = httptest.NewRequest(http.MethodGet, "http://localhost:4566/v1/domain?domain=d", nil)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AK/20260101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=x")

	if servetest.Claims(h, r) {
		t.Error("claimed a request signed for s3")
	}

	r = httptest.NewRequest(http.MethodGet, "http://localhost:4566/v1/domain?domain=d", nil)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AK/20260101/us-east-1/codeartifact/aws4_request, SignedHeaders=host, Signature=x")

	if !servetest.Claims(h, r) {
		t.Error("did not claim a request signed for codeartifact")
	}
}

// TestDenialIsRestJSON proves the 403 keeps the restJson1 shape.
func TestDenialIsRestJSON(t *testing.T) {
	h := codeartifact.New(nil)
	r := httptest.NewRequest(http.MethodGet, "/v1/domain?domain=d", nil)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AK/20260101/us-east-1/codeartifact/aws4_request, SignedHeaders=host, Signature=x")

	w := servetest.Refuse(h, r, cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, "nope"))

	if w.Code != http.StatusForbidden || w.Header().Get("X-Amzn-Errortype") != "AccessDeniedException" {
		t.Fatalf("status=%d errortype=%q", w.Code, w.Header().Get("X-Amzn-Errortype"))
	}

	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content-type = %q, want application/json", ct)
	}

	if !strings.Contains(w.Body.String(), `"message":"nope"`) {
		t.Errorf("body = %s", w.Body.String())
	}
}
