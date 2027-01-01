package s3_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// stream hides the length of a reader, so the SDK sends the body in chunks.
type stream struct{ io.Reader }

// TestSDKChunkedUpload: an object and a part sent as aws-chunked are stored
// without the framing, with and without --enforce-auth.
func TestSDKChunkedUpload(t *testing.T) {
	for name, opts := range map[string][]config.Option{"open": nil, "enforced": {config.WithEnforceAuth()}} {
		t.Run(name, func(t *testing.T) {
			cloud := cloudemu.NewAWS(opts...)
			ts := httptest.NewTLSServer(awsserver.New(awsserver.DriversFrom(cloud)))
			t.Cleanup(ts.Close)

			_, err := cloud.IAM.CreateUser(t.Context(), iamdriver.UserConfig{Name: "dev"})
			require.NoError(t, err)

			key, err := cloud.IAM.CreateAccessKey(t.Context(), iamdriver.AccessKeyConfig{UserName: "dev"})
			require.NoError(t, err)

			var chunked int

			c := s3.NewFromConfig(sdkconfig.AWS("", "us-east-1", key.AccessKeyID, key.SecretAccessKey, ""), func(o *s3.Options) {
				o.BaseEndpoint, o.UsePathStyle = aws.String(ts.URL), true
				o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenSupported
				o.HTTPClient = roundTrip(func(r *http.Request) (*http.Response, error) {
					if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
						chunked++
					}

					return ts.Client().Do(r)
				})
			})

			ctx, bucket, content := t.Context(), aws.String("uploads"), strings.Repeat("0123456789", 20_000)

			_, err = c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: bucket})
			require.NoError(t, err)

			_, err = c.PutObject(ctx, &s3.PutObjectInput{
				Bucket: bucket, Key: aws.String("one"), Body: stream{strings.NewReader(content)}, ContentLength: aws.Int64(int64(len(content))),
				ContentEncoding: aws.String("gzip"),
			})
			require.NoError(t, err)

			got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: bucket, Key: aws.String("one")})
			require.NoError(t, err)

			data, err := io.ReadAll(got.Body)
			require.NoError(t, err)
			require.True(t, content == string(data), "%d bytes stored, want the %d that were sent", len(data), len(content))
			require.Equal(t, "gzip", aws.ToString(got.ContentEncoding))

			up, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: bucket, Key: aws.String("parts")})
			require.NoError(t, err)

			part, err := c.UploadPart(ctx, &s3.UploadPartInput{
				Bucket: bucket, Key: aws.String("parts"), UploadId: up.UploadId, PartNumber: aws.Int32(1),
				Body: stream{strings.NewReader(content)}, ContentLength: aws.Int64(int64(len(content))),
			})
			require.NoError(t, err)

			_, err = c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
				Bucket: bucket, Key: aws.String("parts"), UploadId: up.UploadId,
				MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1)}}},
			})
			require.NoError(t, err)

			head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: bucket, Key: aws.String("parts")})
			require.NoError(t, err)
			require.EqualValues(t, len(content), aws.ToInt64(head.ContentLength))
			require.Equal(t, 2, chunked, "requests sent in chunks")
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) Do(r *http.Request) (*http.Response, error) { return f(r) }

// TestChunkedBodies sends the bodies of other operations in chunks, as clients
// that chunk every request do, and bodies that do not add up.
func TestChunkedBodies(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	require.NoError(t, cloud.S3.CreateBucket(t.Context(), "b"))
	require.NoError(t, cloud.S3.PutObject(t.Context(), "b", "old", []byte("x"), "", nil))

	send := func(method, path, length, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Encoding", "aws-chunked")
		req.Header.Set("X-Amz-Decoded-Content-Length", length)

		resp, err := http.DefaultTransport.RoundTrip(req)
		require.NoError(t, err)

		defer resp.Body.Close()

		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		return resp.StatusCode, string(out)
	}

	status, out := send(http.MethodPut, "/b?tagging", "78",
		"4e\r\n<Tagging><TagSet><Tag><Key>team</Key><Value>a</Value></Tag></TagSet></Tagging>\r\n0\r\n\r\n")
	require.Less(t, status, 300, out)

	tags, err := cloud.S3.GetBucketTagging(t.Context(), "b")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"team": "a"}, tags)

	status, out = send(http.MethodPost, "/b?delete", "50", "32\r\n<Delete><Object><Key>old</Key></Object></Delete>  \r\n0\r\n\r\n")
	require.Equal(t, http.StatusOK, status, out)

	_, err = cloud.S3.HeadObject(t.Context(), "b", "old")
	require.Error(t, err)

	for _, path := range []string{"/b/k", "/b/k?partNumber=1&uploadId=u"} {
		status, out = send(http.MethodPut, path, "6", "5\r\nhello\r\n0\r\n\r\n")
		require.Equal(t, http.StatusBadRequest, status)
		require.Contains(t, out, "IncompleteBody")
	}

	_, err = cloud.S3.HeadObject(t.Context(), "b", "k")
	require.Error(t, err)
}
