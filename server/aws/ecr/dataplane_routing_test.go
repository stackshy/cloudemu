package ecr_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/azure/acr"
	"github.com/stackshy/cloudemu/v2/server/aws/ecr"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

func newDataPlane(t *testing.T) *ecr.DataPlane {
	t.Helper()

	dp, ok := ecr.NewDataPlane(cloudemu.NewAWS(config.WithClock(config.NewFakeClock(registryNow))).ECR)
	if !ok {
		t.Fatal("NewDataPlane(ECR mock) = false, want the registry v2 surface")
	}

	return dp
}

// TestDataPlaneNeedsRegistrySurface checks a driver without blob storage gets
// no data plane rather than one that fails at request time.
func TestDataPlaneNeedsRegistrySurface(t *testing.T) {
	if _, ok := ecr.NewDataPlane(acr.New(config.NewOptions())); ok {
		t.Fatal("NewDataPlane(ACR mock) = true, want false")
	}
}

// TestDataPlaneMatches checks the handler claims exactly the registry v2 path
// shapes, and leaves the other /v2 services and JSON-RPC requests alone.
func TestDataPlaneMatches(t *testing.T) {
	dp := newDataPlane(t)

	cases := []struct {
		method, path, target string
		want                 bool
	}{
		{http.MethodGet, "/v2/", "", true},
		{http.MethodGet, "/v2", "", true},
		{http.MethodGet, "/v2/app/tags/list", "", true},
		{http.MethodGet, "/v2/team/sub/app/manifests/latest", "", true},
		{http.MethodPut, "/v2/app/manifests/sha256:" + strings.Repeat("a", 64), "", true},
		{http.MethodHead, "/v2/app/blobs/sha256:abc", "", true},
		{http.MethodPost, "/v2/app/blobs/uploads/", "", true},
		{http.MethodPatch, "/v2/app/blobs/uploads/0f1e", "", true},
		{http.MethodGet, "/v2/app/referrers/sha256:abc", "", true},
		{http.MethodGet, "/v2/referrers/manifests/v1", "", true},
		{http.MethodGet, "/v2/app/referrers/", "", false},
		// A repository may itself be named after a marker segment.
		{http.MethodGet, "/v2/blobs/manifests/v1", "", true},
		{http.MethodGet, "/v2/manifests/blobs/sha256:abc", "", true},
		{http.MethodGet, "/v2/my__app/manifests/v1", "", true},
		{http.MethodGet, "/v2/my---app/manifests/v1", "", true},
		// Other /v2 services and malformed shapes.
		{http.MethodGet, "/v2/apis", "", false},
		{http.MethodGet, "/v2/apis/abc123/routes", "", false},
		{http.MethodGet, "/v2/tags/arn:aws:apigateway:us-east-1::/apis/abc", "", false},
		{http.MethodGet, "/v2/email/identities", "", false},
		{http.MethodGet, "/v2/App/manifests/latest", "", false},
		{http.MethodGet, "/v2/app/manifests/", "", false},
		{http.MethodGet, "/v2/my___app/manifests/v1", "", false},
		{http.MethodGet, "/v2/-app/manifests/v1", "", false},
		{http.MethodGet, "/v2/app/manifests/a/b", "", false},
		{http.MethodGet, "/v2/manifests/latest", "", false},
		{http.MethodGet, "/v2/app/blobs/", "", false},
		{http.MethodGet, "/v2/_catalog", "", false},
		{http.MethodGet, "/app/manifests/latest", "", false},
		{http.MethodPost, "/v2/app/tags/list", "AmazonEC2ContainerRegistry_V20150921.ListImages", false},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.target != "" {
			req.Header.Set("X-Amz-Target", tc.target)
		}

		if got := servetest.Claims(dp, req); got != tc.want {
			t.Errorf("claims(%s %s, target %q) = %v, want %v", tc.method, tc.path, tc.target, got, tc.want)
		}
	}
}

// TestDataPlaneDeclinesOtherServices checks registry-shaped paths that
// belong to another service on the shared endpoint are left to it, and that
// the registry Host always reaches the registry.
func TestDataPlaneDeclinesOtherServices(t *testing.T) {
	dp := newDataPlane(t)
	registryHost := "000000000000.dkr.ecr.us-east-1.amazonaws.com"

	sigv4 := func(service string) string {
		return "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/" + service + "/aws4_request, SignedHeaders=host, Signature=00"
	}

	cases := []struct {
		name, method, path, host, auth string
		want                           bool
	}{
		{"SES v2 configuration set named manifests, signed", http.MethodGet,
			"/v2/email/configuration-sets/manifests/event-destinations", "localhost:4566", sigv4("ses"), false},
		{"SES v2 path unsigned", http.MethodGet,
			"/v2/email/configuration-sets/blobs/sha256:x", "localhost:4566", "", false},
		{"API Gateway v2 stage named manifests, signed", http.MethodDelete,
			"/v2/apis/a1/stages/manifests/accesslogsettings", "localhost:4566", sigv4("apigateway"), false},
		{"API Gateway v2 path unsigned", http.MethodDelete,
			"/v2/apis/a1/stages/manifests/accesslogsettings", "localhost:4566", "", false},
		{"API Gateway v2 tags path with an ARN", http.MethodGet,
			"/v2/tags/arn:aws:apigateway:us-east-1::/apis/a1/stages/manifests/x", "localhost:4566", "", false},
		{"presigned for another service", http.MethodGet,
			"/v2/app/manifests/v1?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKID%2F20260101%2Fus-east-1%2Fs3%2Faws4_request" +
				"&X-Amz-Date=20260101T000000Z&X-Amz-SignedHeaders=host&X-Amz-Signature=00", "localhost:4566", "", false},
		{"docker repository named tags", http.MethodGet, "/v2/tags/tags/list", "localhost:4566", "", true},
		{"S3 virtual-hosted key", http.MethodPut, "/v2/app/manifests/latest", "mybucket.s3.localhost:4566", "", false},
		{"S3 regional virtual host", http.MethodGet, "/v2/app/blobs/sha256:x", "b.s3.us-east-1.amazonaws.com", "", false},
		{"S3 dash-region virtual host", http.MethodGet, "/v2/app/blobs/sha256:x", "b.s3-us-west-2.amazonaws.com", "", false},
		{"execute-api host", http.MethodGet, "/v2/app/manifests/v1", "abc.execute-api.localhost:4566", "", false},
		{"Lambda function URL, base path", http.MethodGet, "/v2/", "abc123.lambda-url.us-east-1.on.aws", "", false},
		{"Lambda function URL, registry shape", http.MethodGet, "/v2/orders/tags/list", "abc123.lambda-url.us-east-1.on.aws:4566", "", false},
		{"Lambda function URL, manifests", http.MethodPut, "/v2/users/manifests/latest", "abc123.lambda-url.eu-west-1.on.aws", "", false},
		{"dual-stack registry host", http.MethodGet, "/v2/email/app/manifests/v1", "000000000000.dkr-ecr.us-east-1.on.aws", "", true},
		{"other SigV4 service", http.MethodGet, "/v2/app/manifests/v1", "localhost:4566", sigv4("s3"), false},
		{"docker, unsigned", http.MethodGet, "/v2/app/manifests/v1", "localhost:4566", "", true},
		{"docker with Basic auth", http.MethodGet, "/v2/app/manifests/v1", "localhost:4566", "Basic QVdTOng=", true},
		{"signed for ecr", http.MethodGet, "/v2/app/manifests/v1", "localhost:4566", sigv4("ecr"), true},
		{"repo under a reserved root via registry Host", http.MethodGet, "/v2/email/app/manifests/v1", registryHost, "", true},
		{"registry Host wins over a foreign signature", http.MethodGet, "/v2/app/tags/list", registryHost, sigv4("ses"), true},
		{"base path on S3 virtual host", http.MethodGet, "/v2/", "bucket.s3.localhost", "", false},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Host = tc.host

		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}

		if got := servetest.Claims(dp, req); got != tc.want {
			t.Errorf("%s: claims = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestRegistryHostRegion checks the region read from an ECR registry Host.
func TestRegistryHostRegion(t *testing.T) {
	cases := map[string]string{
		"123456789012.dkr.ecr.eu-west-1.amazonaws.com":          "eu-west-1",
		"123456789012.dkr.ecr.eu-west-1.amazonaws.com:4566":     "eu-west-1",
		"123456789012.DKR.ECR.AP-SOUTH-1.AMAZONAWS.COM":         "ap-south-1",
		"123456789012.dkr.ecr-fips.us-gov-west-1.amazonaws.com": "us-gov-west-1",
		"123456789012.dkr.ecr.cn-north-1.amazonaws.com.cn":      "cn-north-1",
		"123456789012.dkr-ecr.eu-west-2.on.aws":                 "eu-west-2",
		"123456789012.dkr-ecr.eu-west-2.on.aws:4566":            "eu-west-2",
		"123456789012.dkr-ecr-fips.us-east-1.on.aws":            "us-east-1",
		"123456789012.dkr.ecr.eu-west-2.on.aws":                 "",
		"abc.lambda-url.us-east-1.on.aws":                       "",
		"localhost:4566":                                        "",
		"127.0.0.1":                                             "",
		"[::1]:4566":                                            "",
		"ecr.us-east-1.amazonaws.com":                           "",
		"12345.dkr.ecr.us-east-1.amazonaws.com":                 "",
		"123456789012.dkr.ecr.us-east-1.amazonaws.com.evil":     "",
	}

	for host, want := range cases {
		if got := ecr.RegistryHostRegion(host); got != want {
			t.Errorf("RegistryHostRegion(%q) = %q, want %q", host, got, want)
		}
	}
}

// TestStarportBucketRegionAndPublicRoute checks starport bucket routing and
// which of its requests are public under --enforce-auth.
func TestStarportBucketRegionAndPublicRoute(t *testing.T) {
	dp := newDataPlane(t)

	for path, want := range map[string]string{
		"/prod-us-east-1-starport-layer-bucket/000000000000/app/blobs/sha256:abc": "us-east-1",
		"/prod-eu-west-2-starport-layer-bucket/000000000000/a/b/blobs/sha256:abc": "eu-west-2",
		"/prod--starport-layer-bucket/x":                                          "",
		"/mybucket/key":                                                           "",
		"/v2/app/blobs/sha256:abc":                                                "",
	} {
		if got := ecr.StarportBucketRegion(path); got != want {
			t.Errorf("StarportBucketRegion(%q) = %q, want %q", path, got, want)
		}
	}

	signedPath := "/prod-us-east-1-starport-layer-bucket/000000000000/app/blobs/sha256:" + strings.Repeat("a", 64) + "?X-Amz-Signature=deadbeef"
	barePath := "/prod-us-east-1-starport-layer-bucket/000000000000/app/blobs/sha256:" + strings.Repeat("a", 64)

	cases := []struct {
		name, method, target, host string
		wantMatch, wantPublic      bool
	}{
		{"signed starport GET", http.MethodGet, signedPath, "localhost:4566", true, true},
		{"signed starport HEAD", http.MethodHead, signedPath, "localhost:4566", true, true},
		{"signed starport PUT", http.MethodPut, signedPath, "localhost:4566", true, false},
		{"unsigned starport GET", http.MethodGet, barePath, "localhost:4566", true, false},
		{"S3 virtual host starport path", http.MethodGet, signedPath, "mybucket.s3.localhost:4566", false, false},
		{"registry v2 blob GET stays private", http.MethodGet, "/v2/app/blobs/sha256:" + strings.Repeat("a", 64), "localhost:4566", true, false},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Host = tc.host

		if got := servetest.Claims(dp, req); got != tc.wantMatch {
			t.Errorf("%s: claims = %v, want %v", tc.name, got, tc.wantMatch)
		}

		if got := servetest.Public(dp, req); got != tc.wantPublic {
			t.Errorf("%s: public = %v, want %v", tc.name, got, tc.wantPublic)
		}
	}
}

// TestDataPlaneOperationName checks the ECR action each registry request is
// logged (CloudTrail) and governed (IAM) as.
func TestDataPlaneOperationName(t *testing.T) {
	dp := newDataPlane(t)
	digest := "sha256:" + strings.Repeat("b", 64)

	cases := []struct{ method, path, want string }{
		{http.MethodGet, "/v2/", ""},
		{http.MethodGet, "/v2/app/tags/list", "ListImages"},
		{http.MethodGet, "/v2/app/manifests/v1", "BatchGetImage"},
		{http.MethodHead, "/v2/app/manifests/v1", "BatchGetImage"},
		{http.MethodPut, "/v2/app/manifests/v1", "PutImage"},
		{http.MethodDelete, "/v2/app/manifests/" + digest, "BatchDeleteImage"},
		{http.MethodGet, "/v2/app/blobs/" + digest, "GetDownloadUrlForLayer"},
		{http.MethodHead, "/v2/app/blobs/" + digest, "BatchCheckLayerAvailability"},
		{http.MethodPost, "/v2/app/blobs/uploads/", "InitiateLayerUpload"},
		{http.MethodPatch, "/v2/app/blobs/uploads/u1", "UploadLayerPart"},
		{http.MethodPut, "/v2/app/blobs/uploads/u1", "CompleteLayerUpload"},
		{http.MethodGet, "/v2/app/blobs/uploads/u1", ""},
		{http.MethodDelete, "/v2/app/blobs/uploads/u1", ""},
		{http.MethodGet, "/v2/apis", ""},
	}

	for _, tc := range cases {
		if got := dp.OperationName(httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
			t.Errorf("OperationName(%s %s) = %q, want %q", tc.method, tc.path, got, tc.want)
		}
	}

	if got := dp.IAMService(); got != "ecr" {
		t.Errorf("IAMService() = %q, want ecr", got)
	}
}

// TestDataPlaneAuthErrors checks the gate's failures reach docker as OCI
// errors: a 401 with the Basic challenge real ECR sends, and a 403 DENIED.
func TestDataPlaneAuthErrors(t *testing.T) {
	dp := newDataPlane(t)

	req := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	req.Host = "123456789012.dkr.ecr.us-east-1.amazonaws.com"

	rec := servetest.Refuse(dp, req, sigv4.ErrMissingToken())

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: status = %d, want 401", rec.Code)
	}

	want := `Basic realm="https://123456789012.dkr.ecr.us-east-1.amazonaws.com/",service="ecr.amazonaws.com"`
	if got := rec.Header().Get("WWW-Authenticate"); got != want {
		t.Fatalf("WWW-Authenticate = %q, want %q", got, want)
	}

	assertOCICode(t, rec, "UNAUTHORIZED")

	rec = servetest.Refuse(dp, req, cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, "not authorized to perform: ecr:BatchGetImage"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("denial: status = %d, want 403", rec.Code)
	}

	assertOCICode(t, rec, "DENIED")

	layer := httptest.NewRequest(http.MethodGet, "/prod-us-east-1-starport-layer-bucket/000000000000/app/blobs/sha256:abc", nil)

	rec = servetest.Refuse(dp, layer, sigv4.ErrMissingToken())
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "<Error><Code>AccessDenied</Code>") {
		t.Fatalf("layer download: %d %s, want S3's 403 AccessDenied", rec.Code, rec.Body)
	}
}

// TestDataPlaneUnsupportedMethods checks methods a resource does not take.
func TestDataPlaneUnsupportedMethods(t *testing.T) {
	dp := newDataPlane(t)

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v2/"},
		{http.MethodPost, "/v2/app/tags/list"},
		{http.MethodPost, "/v2/app/manifests/v1"},
		{http.MethodPut, "/v2/app/blobs/sha256:abc"},
		{http.MethodGet, "/v2/app/blobs/uploads/"},
		{http.MethodPost, "/v2/app/blobs/uploads/u1"},
	} {
		rec := httptest.NewRecorder()
		dp.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))

		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", tc.method, tc.path, rec.Code)
		}

		assertOCICode(t, rec, "UNSUPPORTED")
	}
}

func assertOCICode(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()

	var env struct {
		Errors []struct{ Code string } `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || len(env.Errors) != 1 || env.Errors[0].Code != code {
		t.Fatalf("body %q, want one OCI error %s (%v)", rec.Body.String(), code, err)
	}

	if rec.Header().Get("Docker-Distribution-API-Version") != "registry/2.0" {
		t.Fatalf("missing Docker-Distribution-API-Version header")
	}
}
