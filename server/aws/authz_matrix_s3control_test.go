package aws

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	"github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/aws/smithy-go"
)

const s3TagReaderPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListTagsForResource",` +
	`"Resource":"arn:aws:s3:::data"}]}`

// s3ControlClient is a real S3 Control client signing with creds. S3 Control
// prefixes the endpoint host with the account ID, so the transport dials the
// test server whatever host it asks for.
func s3ControlClient(ts *httptest.Server, creds aws.Credentials) *s3control.Client {
	addr := ts.Listener.Addr().String()
	dialer := &net.Dialer{}

	return s3control.New(s3control.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(ts.URL),
		Credentials:  aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return creds, nil }),
		HTTPClient: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
		}},
	})
}

// TestAuthzMatrixS3Control authorizes S3 Control tagging per operation on the
// bucket ARN, through the real S3 Control client and its request signing.
func TestAuthzMatrixS3Control(t *testing.T) {
	ts, cloud := matrixServer(t, nil)
	seedS3(t, cloud)

	ctx := context.Background()
	if err := cloud.S3.PutBucketTagging(ctx, "data", map[string]string{"env": "dev"}); err != nil {
		t.Fatalf("PutBucketTagging: %v", err)
	}

	client := s3ControlClient(ts, userWithPolicy(t, cloud, "tagreader", s3TagReaderPolicy))
	account := aws.String("000000000000")
	arn := func(bucket string) *string { return aws.String("arn:aws:s3:::" + bucket) }

	out, err := client.ListTagsForResource(ctx, &s3control.ListTagsForResourceInput{AccountId: account, ResourceArn: arn("data")})
	if err != nil || len(out.Tags) != 1 {
		t.Fatalf("ListTagsForResource(data) = %+v, %v; want the env tag", out, err)
	}

	_, err = client.ListTagsForResource(ctx, &s3control.ListTagsForResourceInput{AccountId: account, ResourceArn: arn("other")})
	wantSDKDenied(t, err, "s3:ListTagsForResource on resource: arn:aws:s3:::other")

	_, err = client.TagResource(ctx, &s3control.TagResourceInput{
		AccountId: account, ResourceArn: arn("data"), Tags: []types.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	wantSDKDenied(t, err, "s3:TagResource on resource: arn:aws:s3:::data")

	_, err = client.UntagResource(ctx, &s3control.UntagResourceInput{AccountId: account, ResourceArn: arn("data"), TagKeys: []string{"env"}})
	wantSDKDenied(t, err, "s3:UntagResource on resource: arn:aws:s3:::data")

	got, err := cloud.S3.GetBucketTagging(ctx, "data")
	if err != nil || got["env"] != "dev" || len(got) != 1 {
		t.Fatalf("tags after denied writes = %v, %v; want env=dev", got, err)
	}
}

func wantSDKDenied(t *testing.T, err error, msg string) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "AccessDenied" || !strings.Contains(apiErr.ErrorMessage(), msg) {
		t.Fatalf("error = %v; want AccessDenied naming %q", err, msg)
	}
}
