package s3control_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	"github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const account = "000000000000"

type clients struct {
	s3      *awss3.Client
	control *s3control.Client
}

// newClients serves S3 and S3 Control from one server. S3 Control prefixes
// the endpoint host with the account ID, so its transport dials the test
// server whatever host it asks for.
func newClients(t *testing.T) clients {
	t.Helper()

	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3}))
	t.Cleanup(ts.Close)

	addr := ts.Listener.Addr().String()
	dialer := &net.Dialer{}
	httpClient := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}}

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithHTTPClient(httpClient),
		awsconfig.WithCredentialsProvider(sdkconfig.AWS("", "", "test", "test", "").Credentials),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return clients{
		s3: awss3.NewFromConfig(cfg, func(o *awss3.Options) {
			o.BaseEndpoint = aws.String(ts.URL)
			o.UsePathStyle = true
		}),
		control: s3control.NewFromConfig(cfg, func(o *s3control.Options) {
			o.BaseEndpoint = aws.String(ts.URL)
		}),
	}
}

func mustCreateBucket(t *testing.T, c clients, bucket string) {
	t.Helper()

	if _, err := c.s3.CreateBucket(context.Background(), &awss3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("CreateBucket(%s): %v", bucket, err)
	}
}

func bucketARN(bucket string) *string { return aws.String("arn:aws:s3:::" + bucket) }

func listTags(t *testing.T, c clients, bucket string) map[string]string {
	t.Helper()

	out, err := c.control.ListTagsForResource(context.Background(), &s3control.ListTagsForResourceInput{
		AccountId:   aws.String(account),
		ResourceArn: bucketARN(bucket),
	})
	if err != nil {
		t.Fatalf("ListTagsForResource(%s): %v", bucket, err)
	}

	got := map[string]string{}
	for _, tag := range out.Tags {
		got[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}

	return got
}

func errorCode(t *testing.T, err error) string {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want a smithy.APIError", err, err)
	}

	return apiErr.ErrorCode()
}

// TestSDKBucketTagLifecycle drives tag, list, overwrite and untag on a bucket
// through S3 Control and checks the S3 bucket tagging API sees the same set.
func TestSDKBucketTagLifecycle(t *testing.T) {
	c := newClients(t)
	ctx := context.Background()

	mustCreateBucket(t, c, "tagged")

	if got := listTags(t, c, "tagged"); len(got) != 0 {
		t.Fatalf("untagged bucket tags = %v, want none", got)
	}

	tag := func(tags ...types.Tag) {
		t.Helper()

		if _, err := c.control.TagResource(ctx, &s3control.TagResourceInput{
			AccountId: aws.String(account), ResourceArn: bucketARN("tagged"), Tags: tags,
		}); err != nil {
			t.Fatalf("TagResource: %v", err)
		}
	}

	tag(types.Tag{Key: aws.String("env"), Value: aws.String("dev")}, types.Tag{Key: aws.String("team"), Value: aws.String("core")})
	// TagResource adds to the set and overwrites existing keys.
	tag(types.Tag{Key: aws.String("env"), Value: aws.String("prod")}, types.Tag{Key: aws.String("cost"), Value: aws.String("42")})

	want := map[string]string{"env": "prod", "team": "core", "cost": "42"}
	if got := listTags(t, c, "tagged"); !reflect.DeepEqual(got, want) {
		t.Fatalf("tags = %v, want %v", got, want)
	}

	s3Tags, err := c.s3.GetBucketTagging(ctx, &awss3.GetBucketTaggingInput{Bucket: aws.String("tagged")})
	if err != nil {
		t.Fatalf("GetBucketTagging: %v", err)
	}

	if len(s3Tags.TagSet) != len(want) {
		t.Fatalf("GetBucketTagging = %d tags, want %d", len(s3Tags.TagSet), len(want))
	}

	if _, err := c.control.UntagResource(ctx, &s3control.UntagResourceInput{
		AccountId: aws.String(account), ResourceArn: bucketARN("tagged"), TagKeys: []string{"env", "absent"},
	}); err != nil {
		t.Fatalf("UntagResource: %v", err)
	}

	want = map[string]string{"team": "core", "cost": "42"}
	if got := listTags(t, c, "tagged"); !reflect.DeepEqual(got, want) {
		t.Fatalf("tags after untag = %v, want %v", got, want)
	}

	// Removing the last tags leaves the bucket with no tag set at all.
	if _, err := c.control.UntagResource(ctx, &s3control.UntagResourceInput{
		AccountId: aws.String(account), ResourceArn: bucketARN("tagged"), TagKeys: []string{"team", "cost"},
	}); err != nil {
		t.Fatalf("UntagResource (all): %v", err)
	}

	if got := listTags(t, c, "tagged"); len(got) != 0 {
		t.Fatalf("tags after removing all = %v, want none", got)
	}

	_, err = c.s3.GetBucketTagging(ctx, &awss3.GetBucketTaggingInput{Bucket: aws.String("tagged")})
	if code := errorCode(t, err); code != "NoSuchTagSet" {
		t.Fatalf("GetBucketTagging after removing all = %q, want NoSuchTagSet", code)
	}
}

// TestSDKBucketTagErrors checks the error codes for a missing bucket and an
// ARN that is not a general purpose bucket.
func TestSDKBucketTagErrors(t *testing.T) {
	c := newClients(t)
	ctx := context.Background()

	tests := []struct {
		name string
		arn  string
		code string
	}{
		{name: "missing bucket", arn: "arn:aws:s3:::no-such-bucket", code: "NoSuchBucket"},
		{name: "object ARN", arn: "arn:aws:s3:::bucket/key", code: "InvalidRequest"},
		{name: "not an ARN", arn: "bucket", code: "InvalidRequest"},
		{name: "other service", arn: "arn:aws:iam:s3:::bucket", code: "InvalidRequest"},
		{name: "regional ARN", arn: "arn:aws:s3:us-east-1:000000000000:bucket", code: "InvalidRequest"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.control.ListTagsForResource(ctx, &s3control.ListTagsForResourceInput{
				AccountId: aws.String(account), ResourceArn: aws.String(tc.arn),
			})
			if code := errorCode(t, err); code != tc.code {
				t.Fatalf("ListTagsForResource(%s) = %q, want %q", tc.arn, code, tc.code)
			}
		})
	}
}

// TestS3BucketNamedLikeControlPath checks a path-style S3 request for a bucket
// named "v20180820" still reaches S3: only requests with the S3 Control
// account header are claimed by this handler.
func TestS3BucketNamedLikeControlPath(t *testing.T) {
	c := newClients(t)
	ctx := context.Background()

	mustCreateBucket(t, c, "v20180820")

	if _, err := c.s3.PutObject(ctx, &awss3.PutObjectInput{
		Bucket: aws.String("v20180820"), Key: aws.String("tags/arn:aws:s3:::x"), Body: strings.NewReader("hi"),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	if _, err := c.s3.GetObject(ctx, &awss3.GetObjectInput{
		Bucket: aws.String("v20180820"), Key: aws.String("tags/arn:aws:s3:::x"),
	}); err != nil {
		t.Fatalf("GetObject: %v", err)
	}
}
