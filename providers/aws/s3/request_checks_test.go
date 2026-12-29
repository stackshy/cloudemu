package s3

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func assertReason(t *testing.T, err error, code cerrors.Code, reason string) {
	t.Helper()

	if err == nil || cerrors.GetCode(err) != code || cerrors.ReasonOf(err) != reason {
		t.Errorf("err = %v, want code %v and reason %q", err, code, reason)
	}
}

func TestCheckBucketName(t *testing.T) {
	m := newTestMock()

	for _, name := range []string{"abc", "my-bucket.logs", "0a0"} {
		requireNoError(t, m.CheckBucketName(name))
	}

	for _, name := range []string{"", "ab", "Upper", "a..b", "-ab", "ab-", "10.0.0.1", "a_b"} {
		assertReason(t, m.CheckBucketName(name), cerrors.InvalidArgument, "InvalidBucketName")
	}
}

func TestPartNumberLimits(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))

	mp, err := m.CreateMultipartUpload(ctx, "bkt", "k", "")
	requireNoError(t, err)

	for _, n := range []int{1, 10000} {
		_, err := m.UploadPart(ctx, "bkt", "k", mp.UploadID, n, []byte("x"))
		requireNoError(t, err)
	}

	for _, n := range []int{-1, 0, 10001} {
		_, err := m.UploadPart(ctx, "bkt", "k", mp.UploadID, n, []byte("x"))
		assertReason(t, err, cerrors.InvalidArgument, "")
	}
}

func TestCompleteMultipartUploadWithoutParts(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))

	mp, err := m.CreateMultipartUpload(ctx, "bkt", "k", "")
	requireNoError(t, err)

	assertReason(t, m.CompleteMultipartUpload(ctx, "bkt", "k", mp.UploadID, nil), cerrors.InvalidArgument, "MalformedXML")
	assertReason(t, m.CheckParts(nil), cerrors.InvalidArgument, "MalformedXML")
}

func TestCopyOntoItself(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.PutObject(ctx, "bkt", "k", []byte("x"), "", nil))

	same := driver.CopyObjectRequest{DstBucket: "bkt", DstKey: "k", Src: driver.CopySource{Bucket: "bkt", Key: "k"}}
	_, err := m.CopyObjectV2(ctx, &same)
	assertReason(t, err, cerrors.InvalidArgument, "InvalidRequest")

	replace, class, attributes, other := same, same, same, same
	replace.ReplaceMetadata = true
	class.SystemProps.StorageClass = "STANDARD_IA"
	attributes.ChangesAttributes = true
	other.DstKey = "k2"

	for _, req := range []*driver.CopyObjectRequest{&replace, &class, &attributes, &other} {
		_, err := m.CopyObjectV2(ctx, req)
		requireNoError(t, err)
	}
}

func TestHeadBucket(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucketInRegion(ctx, "eu", "EU"))

	info, err := m.HeadBucket(ctx, "eu")
	requireNoError(t, err)
	assertEqual(t, "eu-west-1", info.Region)

	_, err = m.HeadBucket(ctx, "ghost")
	assertReason(t, err, cerrors.NotFound, "NoSuchBucket")

	m.buckets.Set("old", newBucket("old", "", ""))

	info, err = m.HeadBucket(ctx, "old")
	requireNoError(t, err)
	assertEqual(t, "us-east-1", info.Region)
}
