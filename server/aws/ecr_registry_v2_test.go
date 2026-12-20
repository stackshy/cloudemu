package aws_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsct "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	awssesv2 "github.com/aws/aws-sdk-go-v2/service/sesv2"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// The ECR registry v2 data plane through the assembled AWS server: region
// routing by registry Host, coexistence with the other /v2 services, the
// CloudTrail events docker traffic records, and the auth gate's OCI 401.

const (
	registryHostWest = "000000000000.dkr.ecr.us-west-2.amazonaws.com"
	ociManifest      = "application/vnd.oci.image.manifest.v1+json"
)

// v2Do sends one unsigned registry request, optionally to a registry Host and
// with extra headers.
func v2Do(t *testing.T, base, method, path, host string, body []byte, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, base+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if host != "" {
		req.Host = host
	}

	for k, v := range hdr {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, resp.Header, data
}

// newClockedAWS returns an AWS provider on a fixed clock.
func newClockedAWS() *awsprovider.Provider {
	return cloudemu.NewAWS(config.WithClock(config.NewFakeClock(time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC))))
}

func sha(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// pushMinimalImage pushes a config blob and a manifest tagged tag, returning
// the manifest digest.
func pushMinimalImage(t *testing.T, base, host, repo, tag string) string {
	t.Helper()

	config := []byte(`{"os":"linux"}`)

	code, _, body := v2Do(t, base, http.MethodPost, "/v2/"+repo+"/blobs/uploads/?digest="+sha(config), host, config, nil)
	if code != http.StatusCreated {
		t.Fatalf("upload config: %d %s", code, body)
	}

	manifest := []byte(`{"schemaVersion":2,"mediaType":"` + ociManifest + `","config":{"mediaType":` +
		`"application/vnd.oci.image.config.v1+json","digest":"` + sha(config) + `","size":14},"layers":[]}`)

	code, _, body = v2Do(t, base, http.MethodPut, "/v2/"+repo+"/manifests/"+tag, host, manifest,
		map[string]string{"Content-Type": ociManifest})
	if code != http.StatusCreated {
		t.Fatalf("PUT manifest: %d %s", code, body)
	}

	return sha(manifest)
}

// TestRegistryV2RoutesByRegistryHost checks an unsigned registry request is
// served by the region its <account>.dkr.ecr.<region>.amazonaws.com Host names,
// while a path-only (localhost) request reaches the default region.
func TestRegistryV2RoutesByRegistryHost(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	west := awsecr.NewFromConfig(regionCfg(t, ts.URL, regionWest))
	if _, err := west.CreateRepository(ctx, &awsecr.CreateRepositoryInput{RepositoryName: aws.String("westapp")}); err != nil {
		t.Fatalf("west CreateRepository: %v", err)
	}

	digest := pushMinimalImage(t, ts.URL, registryHostWest, "westapp", "v1")

	code, hdr, _ := v2Do(t, ts.URL, http.MethodHead, "/v2/westapp/manifests/v1", registryHostWest, nil, nil)
	if code != http.StatusOK || hdr.Get("Docker-Content-Digest") != digest {
		t.Fatalf("west HEAD manifest = %d %q, want 200 %s", code, hdr.Get("Docker-Content-Digest"), digest)
	}

	// The default region (localhost, and the east registry host) has no such
	// repository.
	for _, host := range []string{"", "000000000000.dkr.ecr.us-east-1.amazonaws.com"} {
		code, _, body := v2Do(t, ts.URL, http.MethodGet, "/v2/westapp/tags/list", host, nil, nil)
		if code != http.StatusNotFound || !strings.Contains(string(body), "NAME_UNKNOWN") {
			t.Fatalf("host %q tags/list = %d %s, want 404 NAME_UNKNOWN", host, code, body)
		}
	}

	// The JSON control plane in us-west-2 sees the image pushed by Host.
	out, err := west.ListImages(ctx, &awsecr.ListImagesInput{RepositoryName: aws.String("westapp")})
	if err != nil || len(out.ImageIds) != 1 || aws.ToString(out.ImageIds[0].ImageDigest) != digest {
		t.Fatalf("west ListImages = %+v, %v", out, err)
	}
}

// TestRegistryV2CoexistsWithOtherV2Services checks the registry handler in the
// full AWS server leaves API Gateway v2 and SES v2 paths to their handlers and
// still serves registry paths.
func TestRegistryV2CoexistsWithOtherV2Services(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(newClockedAWS()))
	t.Cleanup(ts.Close)

	for _, path := range []string{"/v2/apis", "/v2/email/identities"} {
		code, hdr, body := v2Do(t, ts.URL, http.MethodGet, path, "", nil, nil)
		if hdr.Get("Docker-Distribution-API-Version") != "" || strings.Contains(string(body), `"errors"`) {
			t.Fatalf("GET %s answered by the registry: %d %s", path, code, body)
		}
	}

	code, hdr, _ := v2Do(t, ts.URL, http.MethodGet, "/v2/", "", nil, nil)
	if code != http.StatusOK || hdr.Get("Docker-Distribution-API-Version") != "registry/2.0" {
		t.Fatalf("GET /v2/ = %d, headers %v", code, hdr)
	}
}

// TestRegistryV2RecordsCloudTrailEvents checks docker traffic is logged under
// the ECR action names real ECR uses for it.
func TestRegistryV2RecordsCloudTrailEvents(t *testing.T) {
	cloud := newClockedAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := regionCfg(t, ts.URL, regionEast)

	if _, err := awsecr.NewFromConfig(cfg).CreateRepository(ctx, &awsecr.CreateRepositoryInput{
		RepositoryName: aws.String("audited"),
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	pushMinimalImage(t, ts.URL, "", "audited", "v1")
	v2Do(t, ts.URL, http.MethodGet, "/v2/audited/manifests/v1", "", nil, nil)
	v2Do(t, ts.URL, http.MethodHead, "/v2/audited/blobs/"+sha([]byte(`{"os":"linux"}`)), "", nil, nil)

	out, err := awsct.NewFromConfig(cfg).LookupEvents(ctx, &awsct.LookupEventsInput{MaxResults: aws.Int32(50)})
	if err != nil {
		t.Fatalf("LookupEvents: %v", err)
	}

	type recorded struct{ source, readOnly string }

	got := map[string]recorded{}
	for _, e := range out.Events {
		got[aws.ToString(e.EventName)] = recorded{aws.ToString(e.EventSource), aws.ToString(e.ReadOnly)}
	}

	// Layer checks and pulls are reads on AWS; uploads and pushes are writes.
	want := map[string]string{
		"InitiateLayerUpload": "false", "PutImage": "false",
		"BatchGetImage": "true", "BatchCheckLayerAvailability": "true",
	}

	for name, readOnly := range want {
		if got[name] != (recorded{"ecr.amazonaws.com", readOnly}) {
			t.Errorf("event %s = %+v, want source ecr.amazonaws.com, readOnly %s (events %v)", name, got[name], readOnly, got)
		}
	}
}

// TestRegistryV2UnderEnforceAuth checks that with --enforce-auth an unsigned
// docker request (with or without the Basic credential docker login stores) is
// refused with an OCI 401 and Basic challenge, which docker reports as
// "unauthorized", while the JSON control plane keeps its AWS error shape.
func TestRegistryV2UnderEnforceAuth(t *testing.T) {
	cloud := newClockedAWS()
	d := awsserver.DriversFrom(cloud)
	d.EnforceAuth = true

	ts := httptest.NewServer(awsserver.New(d))
	t.Cleanup(ts.Close)

	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("AWS:cloudemu"))

	for _, hdr := range []map[string]string{nil, {"Authorization": basic}} {
		for _, path := range []string{"/v2/", "/v2/app/manifests/latest", "/v2/app/blobs/uploads/"} {
			method := http.MethodGet
			if strings.HasSuffix(path, "uploads/") {
				method = http.MethodPost
			}

			code, h, body := v2Do(t, ts.URL, method, path, "", nil, hdr)
			if code != http.StatusUnauthorized || !strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic realm=") {
				t.Fatalf("%s %s (auth %v) = %d %q, want 401 with Basic challenge", method, path, hdr != nil, code, h.Get("WWW-Authenticate"))
			}

			var env struct {
				Errors []struct{ Code string } `json:"errors"`
			}
			if err := json.Unmarshal(body, &env); err != nil || len(env.Errors) == 0 || env.Errors[0].Code != "UNAUTHORIZED" {
				t.Fatalf("%s %s body = %s, want OCI UNAUTHORIZED", method, path, body)
			}
		}
	}

	code, _, body := v2Do(t, ts.URL, http.MethodPost, "/", "", []byte(`{}`), map[string]string{
		"X-Amz-Target": "AmazonEC2ContainerRegistry_V20150921.DescribeRepositories",
		"Content-Type": "application/x-amz-json-1.1",
	})
	if code != http.StatusForbidden || !strings.Contains(string(body), "MissingAuthenticationToken") {
		t.Fatalf("unsigned JSON call = %d %s, want 403 MissingAuthenticationToken", code, body)
	}
}

// TestRegistryV2LeavesOtherServicesNamesAlone checks names callers choose in
// other services can take a registry path shape without the registry claiming
// the request: an SES v2 configuration set named "manifests" or "blobs", an API
// Gateway v2 stage named "manifests", and an S3 object keyed
// "v2/app/manifests/latest" in a virtual-hosted bucket.
func TestRegistryV2LeavesOtherServicesNamesAlone(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(newClockedAWS()))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	ses := awssesv2.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	for _, name := range []string{"manifests", "blobs"} {
		if _, err := ses.CreateConfigurationSet(ctx, &awssesv2.CreateConfigurationSetInput{
			ConfigurationSetName: aws.String(name),
		}); err != nil {
			t.Fatalf("CreateConfigurationSet(%s): %v", name, err)
		}

		if _, err := ses.GetConfigurationSetEventDestinations(ctx, &awssesv2.GetConfigurationSetEventDestinationsInput{
			ConfigurationSetName: aws.String(name),
		}); err != nil {
			t.Fatalf("GetConfigurationSetEventDestinations(%s): %v", name, err)
		}
	}

	// Unsigned requests on the shared endpoint to the other /v2 services.
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/v2/email/configuration-sets/manifests/event-destinations"},
		{http.MethodDelete, "/v2/apis/a1b2c3/stages/manifests/accesslogsettings"},
	} {
		_, hdr, body := v2Do(t, ts.URL, req.method, req.path, "", nil, nil)
		if hdr.Get("Docker-Distribution-API-Version") != "" {
			t.Fatalf("%s %s answered by the registry: %s", req.method, req.path, body)
		}
	}

	// S3 virtual-hosted object whose key looks like a registry path.
	const vhost = "regbucket.s3.localhost"

	if code, _, body := v2Do(t, ts.URL, http.MethodPut, "/", vhost, nil, nil); code != http.StatusOK {
		t.Fatalf("CreateBucket: %d %s", code, body)
	}

	if code, hdr, body := v2Do(t, ts.URL, http.MethodPut, "/v2/app/manifests/latest", vhost, []byte("payload"), nil); code != http.StatusOK ||
		hdr.Get("Docker-Distribution-API-Version") != "" {
		t.Fatalf("PutObject: %d %s", code, body)
	}

	if code, _, body := v2Do(t, ts.URL, http.MethodGet, "/v2/app/manifests/latest", vhost, nil, nil); code != http.StatusOK ||
		string(body) != "payload" {
		t.Fatalf("GetObject: %d %q", code, body)
	}
}

// TestRegistryV2LeavesLambdaFunctionURLsAlone checks a Lambda function URL
// request whose path takes a registry shape (/v2/, /v2/<x>/tags/list,
// /v2/<x>/manifests/<ref>) still invokes the function: the registry handler
// registers ahead of Lambda on the shared endpoint.
func TestRegistryV2LeavesLambdaFunctionURLsAlone(t *testing.T) {
	cloud := newClockedAWS()
	ts := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	lam := awslambda.NewFromConfig(regionCfg(t, ts.URL, regionEast))

	if _, err := lam.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("v2-paths"),
		Runtime:      lambdatypes.RuntimeProvidedal2023,
		Role:         aws.String("arn:aws:iam::000000000000:role/test"),
		Handler:      aws.String("main"),
		Code:         &lambdatypes.FunctionCode{ZipFile: []byte("package")},
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	cloud.Lambda.RegisterHandler("v2-paths", func(_ context.Context, payload []byte) ([]byte, error) {
		var ev struct {
			RawPath string `json:"rawPath"`
		}

		_ = json.Unmarshal(payload, &ev)

		return json.Marshal(map[string]any{"statusCode": http.StatusOK, "body": "lambda:" + ev.RawPath})
	})

	created, err := lam.CreateFunctionUrlConfig(ctx, &awslambda.CreateFunctionUrlConfigInput{
		FunctionName: aws.String("v2-paths"),
		AuthType:     lambdatypes.FunctionUrlAuthTypeNone,
	})
	if err != nil {
		t.Fatalf("CreateFunctionUrlConfig: %v", err)
	}

	fnURL, err := url.Parse(aws.ToString(created.FunctionUrl))
	if err != nil {
		t.Fatalf("parse function URL: %v", err)
	}

	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/v2/"},
		{http.MethodGet, "/v2/orders/tags/list"},
		{http.MethodPut, "/v2/users/manifests/latest"},
		{http.MethodHead, "/v2/users/blobs/sha256:" + strings.Repeat("a", 64)},
	} {
		code, hdr, body := v2Do(t, ts.URL, req.method, req.path, fnURL.Host, nil, nil)
		if hdr.Get("Docker-Distribution-API-Version") != "" {
			t.Fatalf("%s %s on %s answered by the registry: %d %s", req.method, req.path, fnURL.Host, code, body)
		}

		if req.method != http.MethodHead && string(body) != "lambda:"+req.path {
			t.Fatalf("%s %s on the function URL = %d %q, want the function's reply", req.method, req.path, code, body)
		}
	}
}
