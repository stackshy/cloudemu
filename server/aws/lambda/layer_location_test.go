package lambda_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newRegionalServer serves every AWS region from one endpoint, as serve does.
func newRegionalServer(t *testing.T, clock config.Clock) string {
	t.Helper()

	base := cloudemu.NewAWS(config.WithClock(clock))
	entry := func(p *awsprovider.Provider) awsserver.RegionEntry {
		return awsserver.RegionEntry{Server: awsserver.New(awsserver.DriversFrom(p)), Provider: p}
	}

	ts := httptest.NewServer(awsserver.NewRegionMux(base.Region, entry(base), func(region string) awsserver.RegionEntry {
		return entry(awsprovider.NewRegional(base.Globals(), config.WithRegion(region), config.WithClock(clock)))
	}))
	t.Cleanup(ts.Close)

	return ts.URL
}

// fetch sends a request the way curl does, without credentials.
func fetch(t *testing.T, method, link string) (*http.Response, []byte) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, link, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp, body
}

// wantS3Error checks for S3's error document.
func wantS3Error(t *testing.T, method, link string, status int, code, message string) {
	t.Helper()

	resp, body := fetch(t, method, link)
	if resp.StatusCode != status || !strings.Contains(string(body), "<Error><Code>"+code+"</Code><Message>"+message) {
		t.Errorf("%s: %d %s, want %d %s %q", method, resp.StatusCode, body, status, code, message)
	}
}

// TestLayerVersionLocationDownloads publishes a layer in two regions and
// downloads each from the links the three operations return.
func TestLayerVersionLocationDownloads(t *testing.T) {
	ctx := context.Background()
	endpoint := newRegionalServer(t, config.RealClock{})

	for _, region := range []string{"us-east-1", "eu-west-1"} {
		client := awslambda.NewFromConfig(sdkconfig.AWS(endpoint, region, "test", "test", ""))
		content := zipWith(t, "python/where.py", region)

		pub, err := client.PublishLayerVersion(ctx, &awslambda.PublishLayerVersionInput{
			LayerName: aws.String("deps"), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
		})
		if err != nil {
			t.Fatalf("PublishLayerVersion: %v", err)
		}

		byName, err := client.GetLayerVersion(ctx, &awslambda.GetLayerVersionInput{
			LayerName: aws.String("deps"), VersionNumber: aws.Int64(1),
		})
		if err != nil {
			t.Fatalf("GetLayerVersion: %v", err)
		}

		byARN, err := client.GetLayerVersionByArn(ctx, &awslambda.GetLayerVersionByArnInput{Arn: pub.LayerVersionArn})
		if err != nil {
			t.Fatalf("GetLayerVersionByArn: %v", err)
		}

		for op, out := range map[string]*lambdatypes.LayerVersionContentOutput{
			"PublishLayerVersion": pub.Content, "GetLayerVersion": byName.Content, "GetLayerVersionByArn": byARN.Content,
		} {
			resp, got := fetch(t, http.MethodGet, aws.ToString(out.Location))
			if resp.StatusCode != http.StatusOK || !bytes.Equal(got, content) {
				t.Errorf("%s in %s: GET Location = %d, %d bytes, want the %d published", op, region, resp.StatusCode, len(got), len(content))
			}

			if ct := resp.Header.Get("Content-Type"); ct != "application/zip" {
				t.Errorf("%s: Content-Type %q, want application/zip", op, ct)
			}

			if sum := base64SHA256(got); sum != aws.ToString(out.CodeSha256) {
				t.Errorf("%s: the download hashes to %s, want CodeSha256 %s", op, sum, aws.ToString(out.CodeSha256))
			}
		}

		resp, _ := fetch(t, http.MethodHead, aws.ToString(byName.Content.Location))
		if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(content)) {
			t.Errorf("HEAD Location = %d, %d bytes, want 200, %d", resp.StatusCode, resp.ContentLength, len(content))
		}
	}
}

// TestLayerVersionLocationRefused checks the S3 errors of an altered link,
// another method, a deleted version and an expired link.
func TestLayerVersionLocationRefused(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	client := awslambda.NewFromConfig(sdkconfig.AWS(newRegionalServer(t, clock), "us-east-1", "test", "test", ""))

	var links []string

	for range 2 {
		out, err := client.PublishLayerVersion(ctx, &awslambda.PublishLayerVersionInput{
			LayerName: aws.String("deps"), Content: &lambdatypes.LayerVersionContentInput{ZipFile: zipWith(t, "lib.txt", "v")},
		})
		if err != nil {
			t.Fatalf("PublishLayerVersion: %v", err)
		}

		links = append(links, aws.ToString(out.Content.Location))
	}

	const mismatch = "SignatureDoesNotMatch"

	wantS3Error(t, http.MethodGet, strings.Replace(links[0], "/deps/1?", "/deps/2?", 1), http.StatusForbidden, mismatch, "The request signature")
	wantS3Error(t, http.MethodGet, strings.Replace(links[0], "/deps/1?", "/deps/x?", 1), http.StatusForbidden, mismatch, "The request signature")

	for param, value := range map[string]string{
		"X-Amz-Signature": strings.Repeat("0", 64), "X-Amz-Expires": "604800", "X-Amz-Date": "20270101T000000Z",
	} {
		link, err := url.Parse(links[0])
		if err != nil {
			t.Fatal(err)
		}

		q := link.Query()
		if param != "X-Amz-Signature" && q.Get(param) == "" {
			t.Fatalf("the link has no %s: %s", param, link)
		}

		q.Set(param, value)
		link.RawQuery = q.Encode()
		wantS3Error(t, http.MethodGet, link.String(), http.StatusForbidden, mismatch, "The request signature")
	}

	wantS3Error(t, http.MethodPut, links[0], http.StatusForbidden, mismatch, "The link is signed for GET.")

	if _, err := client.DeleteLayerVersion(ctx, &awslambda.DeleteLayerVersionInput{
		LayerName: aws.String("deps"), VersionNumber: aws.Int64(1),
	}); err != nil {
		t.Fatalf("DeleteLayerVersion: %v", err)
	}

	wantS3Error(t, http.MethodGet, links[0], http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")

	clock.Advance(10*time.Minute + time.Second)
	wantS3Error(t, http.MethodGet, links[1], http.StatusForbidden, "AccessDenied", "Request has expired")
}

// TestLayerVersionLocationLeavesS3Alone downloads an object whose path looks
// like a layer link from a user's own bucket, with S3's presigned URL.
func TestLayerVersionLocationLeavesS3Alone(t *testing.T) {
	ctx := context.Background()
	client := awss3.NewFromConfig(sdkconfig.AWS(newRegionalServer(t, config.RealClock{}), "us-east-1", "test", "test", ""),
		func(o *awss3.Options) { o.UsePathStyle = true })

	bucket, key := aws.String("snapshots"), aws.String("000000000000/deps/1")

	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: bucket}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := client.PutObject(ctx, &awss3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("mine")}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	req, err := awss3.NewPresignClient(client).PresignGetObject(ctx, &awss3.GetObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("PresignGetObject: %v", err)
	}

	if resp, body := fetch(t, http.MethodGet, req.URL); resp.StatusCode != http.StatusOK || string(body) != "mine" {
		t.Errorf("presigned GET = %d %q, want 200 \"mine\"", resp.StatusCode, body)
	}
}
