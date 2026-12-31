package aws_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsopensearch "github.com/aws/aws-sdk-go-v2/service/opensearch"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestWireRegionOpenSearchDataPlane checks that an unsigned data-plane request
// reaches the region its endpoint names.
func TestWireRegionOpenSearchDataPlane(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS(config.WithClock(clock))))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	out, err := awsopensearch.NewFromConfig(regionCfg(t, ts.URL, regionWest)).CreateDomain(ctx,
		&awsopensearch.CreateDomainInput{DomainName: aws.String("west-dom")})
	if err != nil {
		t.Fatal(err)
	}

	get := func(host, path string) int {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if host != "" {
			req.Host = host
		}

		req.SetBasicAuth("master", "secret")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		_, _ = io.Copy(io.Discard, resp.Body)

		return resp.StatusCode
	}

	if s := get(aws.ToString(out.DomainStatus.Endpoint), "/_cluster/health"); s != http.StatusOK {
		t.Errorf("by host = %d", s)
	}

	if s := get("", "/_opensearch/us-west-2/west-dom/_cluster/health"); s != http.StatusOK {
		t.Errorf("by path = %d", s)
	}

	if s := get("", "/_opensearch/us-east-1/west-dom/_cluster/health"); s != http.StatusNotFound {
		t.Errorf("other region = %d, want 404", s)
	}
}

// TestS3KeysUnderOpenSearchRoot checks that an S3 request keeps an object key
// that looks like a data-plane path.
func TestS3KeysUnderOpenSearchRoot(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := regionCfg(t, ts.URL, regionEast)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })

	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("keys")}); err != nil {
		t.Fatal(err)
	}

	key := "_opensearch/us-east-1/dom/x"
	if _, err := client.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String("keys"), Key: &key, Body: strings.NewReader("v")}); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/"+key, nil)
	req.Host = "keys.s3.us-east-1.amazonaws.com"

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if b, _ := io.ReadAll(resp.Body); string(b) != "v" {
		t.Fatalf("virtual-hosted GET = %d %s", resp.StatusCode, b)
	}
}
