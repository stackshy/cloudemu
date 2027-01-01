package aws_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	route53Scope = "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/route53/aws4_request, SignedHeaders=host, Signature=abc"
	apiGWScope   = "AWS4-HMAC-SHA256 Credential=AKID/20260101/us-east-1/apigateway/aws4_request, SignedHeaders=host, Signature=abc"
)

func notImplementedServer(t *testing.T) *httptest.Server {
	t.Helper()

	p := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: p.S3, DynamoDB: p.DynamoDB, EC2: p.EC2}))
	t.Cleanup(ts.Close)

	return ts
}

func do(t *testing.T, req *http.Request) (*http.Response, string) {
	t.Helper()

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp, string(b)
}

func TestUnknownOperationEnvelopes(t *testing.T) {
	ts := notImplementedServer(t)

	t.Run("awsJson unknown target", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader("{}"))
		req.Header.Set("X-Amz-Target", "NoSuchService_20200101.DoThing")
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")

		resp, body := do(t, req)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Equal(t, "UnknownOperationException", resp.Header.Get("X-Amzn-Errortype"))

		var m map[string]string
		require.NoError(t, json.Unmarshal([]byte(body), &m))
		assert.Equal(t, "UnknownOperationException", m["__type"])
	})

	t.Run("query unknown action", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader("Action=BogusAction&Version=2016-11-15"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, body := do(t, req)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Contains(t, body, "<Code>InvalidAction</Code>")
		assert.Contains(t, resp.Header.Get("Content-Type"), "xml")
	})

	for name, tc := range map[string]struct{ body, code string }{
		"query without an action": {"Foo=bar", "MissingAction"},
		"query form malformed":    {"Action=%zz", "InvalidRequest"},
	} {
		t.Run(name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			resp, body := do(t, req)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, "<Code>"+tc.code+"</Code>")
		})
	}

	t.Run("restJson signed for another service", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/restapis/abc/stages", nil)
		req.Header.Set("Authorization", apiGWScope)
		req.Header.Set("Accept", "application/json")

		resp, body := do(t, req)
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		assert.Equal(t, "UnknownOperationException", resp.Header.Get("X-Amzn-Errortype"))
		assert.Contains(t, body, "UnknownOperationException")
	})

	t.Run("restXml signed for another service", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/2013-04-01/hostedzone", nil)
		req.Header.Set("Authorization", route53Scope)

		resp, body := do(t, req)
		assert.Equal(t, http.StatusNotImplemented, resp.StatusCode)
		assert.Contains(t, body, "<Code>NotImplemented</Code>")
	})

	t.Run("rpc-v2-cbor", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/service/Nope/operation/Thing", bytes.NewReader(nil))
		req.Header.Set("Smithy-Protocol", "rpc-v2-cbor")
		req.Header.Set("Authorization", apiGWScope)

		resp, _ := do(t, req)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Equal(t, "application/cbor", resp.Header.Get("Content-Type"))
	})
}

func TestUnknownOperationSDKTypedErrors(t *testing.T) {
	_, cfg := newTestServer(t)

	t.Run("generic api error code from raw envelope", func(t *testing.T) {
		ts := notImplementedServer(t)
		c := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) {
			o.BaseEndpoint = awssdk.String(ts.URL)
			o.APIOptions = append(o.APIOptions, rewriteTarget("Unregistered_20200101.Op"))
		})

		_, err := c.ListTables(context.Background(), &dynamodb.ListTablesInput{})
		require.Error(t, err)

		var ae smithy.APIError
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, "UnknownOperationException", ae.ErrorCode())
	})
}

// TestUnmatchedPathsKeepS3Working proves the new unmatched-request writer does
// not change S3 routing: presigned, browser-form, anonymous and admin-adjacent
// requests all still reach their handlers.
func TestUnmatchedPathsKeepS3Working(t *testing.T) {
	ts := notImplementedServer(t)
	_, cfg := newTestServer(t)

	s3c := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = awssdk.String(ts.URL)
		o.UsePathStyle = true
	})

	ctx := context.Background()
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: awssdk.String("pub")})
	require.NoError(t, err)

	_, err = s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: awssdk.String("pub"), Key: awssdk.String("k"), Body: strings.NewReader("hello"),
		ACL: "public-read",
	})
	require.NoError(t, err)

	ps := s3.NewPresignClient(s3c)

	t.Run("presigned GET", func(t *testing.T) {
		pr, err := ps.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: awssdk.String("pub"), Key: awssdk.String("k")},
			s3.WithPresignExpires(time.Minute))
		require.NoError(t, err)

		req, _ := http.NewRequest(http.MethodGet, pr.URL, nil)
		resp, body := do(t, req)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "hello", body)
		assert.Empty(t, req.Header.Get("Authorization"))
	})

	t.Run("presigned PUT", func(t *testing.T) {
		pr, err := ps.PresignPutObject(ctx, &s3.PutObjectInput{Bucket: awssdk.String("pub"), Key: awssdk.String("up")},
			s3.WithPresignExpires(time.Minute))
		require.NoError(t, err)

		req, _ := http.NewRequest(http.MethodPut, pr.URL, strings.NewReader("data"))
		resp, _ := do(t, req)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("anonymous GET of public object", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/pub/k", nil)
		resp, body := do(t, req)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "hello", body)
	})

	t.Run("multipart browser-form POST", func(t *testing.T) {
		var buf bytes.Buffer

		mw := multipart.NewWriter(&buf)
		require.NoError(t, mw.WriteField("key", "form-key"))
		fw, err := mw.CreateFormFile("file", "f.txt")
		require.NoError(t, err)
		_, _ = fw.Write([]byte("form body"))
		require.NoError(t, mw.Close())

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/pub", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, body := do(t, req)
		// The S3 handler claims the request exactly as before (it answers its own
		// 405 for a form POST); the unknown-operation writer must not.
		assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode, body)
		assert.Contains(t, body, "MethodNotAllowed")
		assert.NotContains(t, body, "NotImplemented")
	})
}

// rewriteTarget returns an API option that replaces the X-Amz-Target header
// right before the request is sent, so a real SDK client can emit an
// operation no handler serves.
func rewriteTarget(target string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		return stack.Build.Add(middleware.BuildMiddlewareFunc("rewriteTarget",
			func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (
				middleware.BuildOutput, middleware.Metadata, error,
			) {
				if req, ok := in.Request.(*smithyhttp.Request); ok {
					req.Header.Set("X-Amz-Target", target)
				}

				return next.HandleBuild(ctx, in)
			}), middleware.After)
	}
}
