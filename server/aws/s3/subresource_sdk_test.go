// subresource_sdk_test.go: real aws-sdk-go-v2 tests that a bucket
// sub-resource the handler does not serve answers 501 and never runs bucket
// CRUD.
package s3_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
)

// bodyCapture is an SDK HTTP client that counts the requests it sends and
// keeps the body of the last answer.
type bodyCapture struct {
	base *awshttp.BuildableClient
	mu   sync.Mutex
	sent int
	last []byte
}

func (c *bodyCapture) Do(r *http.Request) (*http.Response, error) {
	resp, err := c.base.Do(r)
	if err != nil {
		return nil, err
	}

	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil {
		return nil, err
	}

	resp.Body = io.NopCloser(bytes.NewReader(b))

	c.mu.Lock()
	c.sent++
	c.last = b
	c.mu.Unlock()

	return resp, nil
}

// take returns the requests sent and the last answer since the previous take.
func (c *bodyCapture) take() (sent int, last []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sent, last = c.sent, c.last
	c.sent, c.last = 0, nil

	return sent, last
}

// withCapture sends one call through c.
func withCapture(c *bodyCapture) func(*awss3.Options) {
	return func(o *awss3.Options) { o.HTTPClient = c }
}

// withoutValidation drops the SDK's client-side check of required members,
// so a zero input still reaches the server.
func withoutValidation(o *awss3.Options) {
	o.APIOptions = append(o.APIOptions, func(s *middleware.Stack) error {
		_, _ = s.Initialize.Remove("OperationInputValidation")
		return nil
	})
}

// bucketExists reports whether HeadBucket finds bucket.
func bucketExists(t *testing.T, client *awss3.Client, bucket string) bool {
	t.Helper()

	_, err := client.HeadBucket(context.Background(), &awss3.HeadBucketInput{Bucket: aws.String(bucket)})
	if err == nil {
		return true
	}

	var re *awshttp.ResponseError
	if !errors.As(err, &re) || re.HTTPStatusCode() != http.StatusNotFound {
		t.Fatalf("HeadBucket %s: %v", bucket, err)
	}

	return false
}

// TestSDKUnknownBucketSubresourceAnswersNotImplemented: S3 operations the
// handler does not implement answer 501 NotImplemented; the empty bucket they
// name stays, and a missing bucket is not created.
func TestSDKUnknownBucketSubresourceAnswersNotImplemented(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "sub-501")

	_, err := client.DeleteBucketAnalyticsConfiguration(ctx, &awss3.DeleteBucketAnalyticsConfigurationInput{
		Bucket: aws.String("sub-501"), Id: aws.String("x"),
	})
	requireAPIError(t, err, http.StatusNotImplemented, "NotImplemented")

	_, err = client.DeleteBucketInventoryConfiguration(ctx, &awss3.DeleteBucketInventoryConfigurationInput{
		Bucket: aws.String("sub-501"), Id: aws.String("x"),
	})
	requireAPIError(t, err, http.StatusNotImplemented, "NotImplemented")

	if !bucketExists(t, client, "sub-501") {
		t.Fatal("the bucket is gone after DELETE ?analytics and ?inventory")
	}

	_, err = client.GetBucketIntelligentTieringConfiguration(ctx, &awss3.GetBucketIntelligentTieringConfigurationInput{
		Bucket: aws.String("sub-501"), Id: aws.String("x"),
	})
	requireAPIError(t, err, http.StatusNotImplemented, "NotImplemented")

	_, err = client.PutBucketAnalyticsConfiguration(ctx, &awss3.PutBucketAnalyticsConfigurationInput{
		Bucket: aws.String("sub-missing"), Id: aws.String("x"), AnalyticsConfiguration: &types.AnalyticsConfiguration{
			Id: aws.String("x"), StorageClassAnalysis: &types.StorageClassAnalysis{},
		},
	})
	requireAPIError(t, err, http.StatusNotImplemented, "NotImplemented")

	if bucketExists(t, client, "sub-missing") {
		t.Fatal("PUT ?analytics created the missing bucket")
	}
}

// TestSDKPresignedBucketCRUD: the query authentication keys of a presigned
// URL keep a request on bucket CRUD; a presigned DeleteBucket deletes.
func TestSDKPresignedBucketCRUD(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCreateBucket(t, client, "presigned-crud")

	req, err := awss3.NewPresignClient(client).PresignDeleteBucket(ctx, &awss3.DeleteBucketInput{Bucket: aws.String("presigned-crud")})
	if err != nil {
		t.Fatalf("PresignDeleteBucket: %v", err)
	}

	if !strings.Contains(req.URL, "X-Amz-Signature=") {
		t.Fatalf("presigned URL %s has no X-Amz-Signature", req.URL)
	}

	hreq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		t.Fatalf("presigned DELETE: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("presigned DELETE = %d, want 204", resp.StatusCode)
	}

	if bucketExists(t, client, "presigned-crud") {
		t.Fatal("the bucket is still there after the presigned DeleteBucket")
	}
}

// bucketCRUDOps are the operations whose job is to create, delete or list a
// bucket: the only ones that may change whether it exists or answer a
// ListBucketResult.
func bucketCRUDOps() map[string]bool {
	return map[string]bool{"CreateBucket": true, "DeleteBucket": true, "ListObjects": true, "ListObjectsV2": true}
}

// bucketLevelOps returns every *s3.Client method named DeleteBucket*,
// PutBucket* or GetBucket*, plus every other method whose input names a bucket
// and no key, minus bucket CRUD itself. A new SDK operation is covered without
// editing the guard.
func bucketLevelOps(t *testing.T) []reflect.Method {
	t.Helper()

	ct := reflect.TypeFor[*awss3.Client]()
	crud := bucketCRUDOps()

	var ops []reflect.Method

	for i := range ct.NumMethod() {
		m := ct.Method(i)
		if crud[m.Name] || m.Type.NumIn() != 4 || !m.Type.IsVariadic() {
			continue
		}

		in := m.Type.In(2)
		if in.Kind() != reflect.Pointer || in.Elem().Kind() != reflect.Struct {
			continue
		}

		_, hasBucket := in.Elem().FieldByName("Bucket")
		_, hasKey := in.Elem().FieldByName("Key")
		named := strings.HasPrefix(m.Name, "DeleteBucket") || strings.HasPrefix(m.Name, "PutBucket") || strings.HasPrefix(m.Name, "GetBucket")

		if named && !hasBucket {
			t.Fatalf("%s has no Bucket member", m.Name)
		}

		if named || (hasBucket && !hasKey) {
			ops = append(ops, m)
		}
	}

	if len(ops) < 60 {
		t.Fatalf("found %d bucket-level operations, want at least 60: the reflection no longer matches the SDK", len(ops))
	}

	return ops
}

// callZero calls m with a zero input that names bucket, sent through cp and
// with client-side validation off. The answer is ignored; the caller checks
// what the request did.
func callZero(client *awss3.Client, m reflect.Method, bucket string, cp *bodyCapture) {
	in := reflect.New(m.Type.In(2).Elem())
	in.Elem().FieldByName("Bucket").Set(reflect.ValueOf(aws.String(bucket)))

	opts := []func(*awss3.Options){withCapture(cp), withoutValidation, func(o *awss3.Options) { o.RetryMaxAttempts = 1 }}

	m.Func.CallSlice([]reflect.Value{reflect.ValueOf(client), reflect.ValueOf(context.Background()), in, reflect.ValueOf(opts)})
}

// TestGuardBucketSubresourcesNeverHitBucketCRUD: no bucket-level operation
// other than bucket CRUD deletes an empty bucket, creates a missing one or
// answers the bucket's object listing. The bucket is empty, so a request that
// falls through to DeleteBucket would delete it.
func TestGuardBucketSubresourcesNeverHitBucketCRUD(t *testing.T) {
	client := newSDKClient(t)
	cp := &bodyCapture{base: awshttp.NewBuildableClient()}

	for i, m := range bucketLevelOps(t) {
		t.Run(m.Name, func(t *testing.T) {
			bucket := fmt.Sprintf("guard-%d", i)
			mustCreateBucket(t, client, bucket)

			cp.take()
			callZero(client, m, bucket, cp)

			sent, last := cp.take()
			if sent == 0 {
				t.Fatalf("%s sent no request: the guard proves nothing for it", m.Name)
			}

			if bytes.Contains(last, []byte("<ListBucketResult")) {
				t.Errorf("%s answered the object listing: %s", m.Name, last)
			}

			if bytes.Contains(last, []byte("<Code>MethodNotAllowed</Code>")) {
				t.Errorf("%s answered 405 for its own method: an unserved sub-resource answers 501: %s", m.Name, last)
			}

			if !bucketExists(t, client, bucket) {
				t.Errorf("%s deleted the bucket", m.Name)
			}

			missing := bucket + "-missing"
			callZero(client, m, missing, cp)

			if bucketExists(t, client, missing) {
				t.Errorf("%s created the missing bucket", m.Name)
			}
		})
	}
}
