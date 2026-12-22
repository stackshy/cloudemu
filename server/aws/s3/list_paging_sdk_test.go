package s3_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

func newPagingBucket(t *testing.T, keys ...string) (*awss3.Client, string) {
	t.Helper()

	client := newSDKClient(t)

	const bucket = "paging-bucket"

	mustCreateBucket(t, client, bucket)

	for _, k := range keys {
		if _, err := client.PutObject(context.Background(), &awss3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(k), Body: bytes.NewReader([]byte("x")),
		}); err != nil {
			t.Fatalf("PutObject %s: %v", k, err)
		}
	}

	return client, bucket
}

// pageV1 pages ListObjects the documented way: NextMarker when present,
// otherwise the last key.
func pageV1(t *testing.T, client *awss3.Client, in *awss3.ListObjectsInput) []string {
	t.Helper()

	var got []string

	for range 20 {
		out, err := client.ListObjects(context.Background(), in)
		if err != nil {
			t.Fatalf("ListObjects: %v", err)
		}

		for _, p := range out.CommonPrefixes {
			got = append(got, aws.ToString(p.Prefix))
		}

		for i := range out.Contents {
			got = append(got, aws.ToString(out.Contents[i].Key))
		}

		if !aws.ToBool(out.IsTruncated) {
			return got
		}

		if delimited := in.Delimiter != nil; delimited != (out.NextMarker != nil) {
			t.Fatalf("NextMarker = %v with delimiter = %v", out.NextMarker, delimited)
		}

		in.Marker = out.NextMarker
		if in.Marker == nil {
			in.Marker = out.Contents[len(out.Contents)-1].Key
		}
	}

	t.Fatal("ListObjects did not finish")

	return nil
}

func TestSDKListObjectsV1Paging(t *testing.T) {
	client, bucket := newPagingBucket(t, "a", "b", "p/1", "p/2", "q")

	flat := pageV1(t, client, &awss3.ListObjectsInput{Bucket: aws.String(bucket), MaxKeys: aws.Int32(2)})
	if want := []string{"a", "b", "p/1", "p/2", "q"}; !slices.Equal(flat, want) {
		t.Errorf("flat = %v, want %v", flat, want)
	}

	delimited := pageV1(t, client, &awss3.ListObjectsInput{
		Bucket: aws.String(bucket), MaxKeys: aws.Int32(1), Delimiter: aws.String("/"),
	})
	if want := []string{"a", "b", "p/", "q"}; !slices.Equal(delimited, want) {
		t.Errorf("delimited = %v, want %v", delimited, want)
	}
}

func TestSDKListObjectsV2Paginator(t *testing.T) {
	client, bucket := newPagingBucket(t, "a", "b", "p/1", "p/2", "q")

	pager := awss3.NewListObjectsV2Paginator(client, &awss3.ListObjectsV2Input{
		Bucket: aws.String(bucket), MaxKeys: aws.Int32(1), Delimiter: aws.String("/"), StartAfter: aws.String("a"),
	})

	var got []string

	for pager.HasMorePages() {
		out, err := pager.NextPage(context.Background())
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		if aws.ToInt32(out.KeyCount) != 1 {
			t.Errorf("KeyCount = %d, want 1", aws.ToInt32(out.KeyCount))
		}

		for _, p := range out.CommonPrefixes {
			got = append(got, aws.ToString(p.Prefix))
		}

		for i := range out.Contents {
			got = append(got, aws.ToString(out.Contents[i].Key))
		}
	}

	if want := []string{"b", "p/", "q"}; !slices.Equal(got, want) {
		t.Errorf("paged = %v, want %v", got, want)
	}
}

func assertInvalidArgument(t *testing.T, err error) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidArgument" {
		t.Errorf("error = %v, want InvalidArgument", err)
	}
}

func TestSDKListMaxKeysBounds(t *testing.T) {
	client, bucket := newPagingBucket(t, "a", "b")
	ctx := context.Background()

	for _, tc := range []struct {
		maxKeys int32
		want    int
	}{{0, 0}, {1, 1}, {1001, 2}} {
		v1, err := client.ListObjects(ctx, &awss3.ListObjectsInput{Bucket: &bucket, MaxKeys: &tc.maxKeys})
		if err != nil {
			t.Fatalf("ListObjects %d: %v", tc.maxKeys, err)
		}

		v2, err := client.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: &bucket, MaxKeys: &tc.maxKeys})
		if err != nil {
			t.Fatalf("ListObjectsV2 %d: %v", tc.maxKeys, err)
		}

		vers, err := client.ListObjectVersions(ctx, &awss3.ListObjectVersionsInput{Bucket: &bucket, MaxKeys: &tc.maxKeys})
		if err != nil {
			t.Fatalf("ListObjectVersions %d: %v", tc.maxKeys, err)
		}

		if len(v1.Contents) != tc.want || len(v2.Contents) != tc.want || len(vers.Versions) != tc.want {
			t.Errorf("max-keys=%d: v1=%d v2=%d versions=%d, want %d",
				tc.maxKeys, len(v1.Contents), len(v2.Contents), len(vers.Versions), tc.want)
		}

		truncated := tc.maxKeys == 1
		if aws.ToBool(v1.IsTruncated) != truncated || aws.ToBool(v2.IsTruncated) != truncated ||
			aws.ToBool(vers.IsTruncated) != truncated {
			t.Errorf("max-keys=%d: IsTruncated want %v", tc.maxKeys, truncated)
		}
	}

	_, err := client.ListObjects(ctx, &awss3.ListObjectsInput{Bucket: &bucket, MaxKeys: aws.Int32(-1)})
	assertInvalidArgument(t, err)

	_, err = client.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: &bucket, MaxKeys: aws.Int32(-1)})
	assertInvalidArgument(t, err)

	_, err = client.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: &bucket, ContinuationToken: aws.String("b")})
	assertInvalidArgument(t, err)

	_, err = client.ListObjectVersions(ctx, &awss3.ListObjectVersionsInput{Bucket: &bucket, VersionIdMarker: aws.String("1")})
	assertInvalidArgument(t, err)

	_, err = client.ListMultipartUploads(ctx, &awss3.ListMultipartUploadsInput{Bucket: &bucket, MaxUploads: aws.Int32(-1)})
	assertInvalidArgument(t, err)
}

func TestSDKListEncodingTypeURL(t *testing.T) {
	client, bucket := newPagingBucket(t, "d r/a b+c(1)", "d r/e")

	out, err := client.ListObjects(context.Background(), &awss3.ListObjectsInput{
		Bucket: &bucket, EncodingType: types.EncodingTypeUrl, Marker: aws.String("d r/"),
		Prefix: aws.String("d r/"), Delimiter: aws.String("/"), MaxKeys: aws.Int32(1),
	})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}

	got := []string{
		string(out.EncodingType), aws.ToString(out.Contents[0].Key), aws.ToString(out.Marker),
		aws.ToString(out.NextMarker), aws.ToString(out.Prefix),
	}
	want := []string{"url", "d+r/a+b%2Bc%281%29", "d+r/", "d+r/a+b%2Bc%281%29", "d+r/"}

	if !slices.Equal(got, want) {
		t.Errorf("encoded = %v, want %v", got, want)
	}
}

func TestSDKListObjectVersionsUnknownMarker(t *testing.T) {
	client, bucket := newPagingBucket(t, "a")

	_, err := client.ListObjectVersions(context.Background(), &awss3.ListObjectVersionsInput{
		Bucket: &bucket, KeyMarker: aws.String("a"), VersionIdMarker: aws.String("garbage"),
	})
	assertInvalidArgument(t, err)
}
