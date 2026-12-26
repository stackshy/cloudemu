package drivertest

import (
	"bytes"
	"context"
	"reflect"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// SnapshotBucket is a bucket driver that saves its state.
type SnapshotBucket interface {
	storagedriver.Bucket
	snapshot.Snapshottable
}

const (
	mpBucket = "multipart-snapshot"
	mpKey    = "big/object.bin"

	firstPart  = 1
	secondPart = 2
	thirdPart  = 3

	// mpWriters and mpParts size the concurrent test.
	mpWriters = 4
	mpParts   = 20
)

// RunMultipartSnapshotConformance checks that a multipart upload in progress
// survives a snapshot and restore into a fresh driver from newDriver.
func RunMultipartSnapshotConformance(t *testing.T, newDriver func() SnapshotBucket) {
	t.Helper()

	t.Run("WithBodies", func(t *testing.T) { testMultipartRestored(t, newDriver) })
	t.Run("MetadataOnly", func(t *testing.T) { testMultipartWithoutBodies(t, newDriver) })
	t.Run("Abort", func(t *testing.T) { testMultipartAbortRestored(t, newDriver) })
	t.Run("WhileUploading", func(t *testing.T) { testMultipartWhileUploading(t, newDriver()) })
}

// testMultipartRestored sends two of three parts, restores, sends the third
// and completes the upload.
func testMultipartRestored(t *testing.T, newDriver func() SnapshotBucket) {
	t.Helper()

	ctx := context.Background()
	src := newDriver()
	id := startUpload(t, src)
	sent := []storagedriver.UploadPart{sendPart(t, src, id, firstPart, "first,"), sendPart(t, src, id, secondPart, "second,")}

	dst := restored(t, src, newDriver(), snapshot.Options{IncludeBodies: true})

	want, err := src.ListMultipartUploads(ctx, mpBucket)
	requireNoError(t, err, "ListMultipartUploads on the source")

	got, err := dst.ListMultipartUploads(ctx, mpBucket)
	requireNoError(t, err, "ListMultipartUploads after restore")

	if len(got) != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("uploads after restore = %+v, want %+v", got, want)
	}

	parts, err := dst.ListParts(ctx, mpBucket, mpKey, id)
	requireNoError(t, err, "ListParts after restore")

	if !reflect.DeepEqual(parts, sent) {
		t.Fatalf("parts after restore = %+v, want %+v", parts, sent)
	}

	completeUpload(t, dst, id, append(parts, sendPart(t, dst, id, thirdPart, "third")), "first,second,third")

	left, err := src.ListParts(ctx, mpBucket, mpKey, id)
	requireNoError(t, err, "ListParts on the source")

	if !reflect.DeepEqual(left, sent) {
		t.Fatalf("the source shares its upload with the restored driver: %+v, want %+v", left, sent)
	}
}

// testMultipartWithoutBodies restores a metadata-only snapshot: the upload is
// open and has no parts, so the client sends them again.
func testMultipartWithoutBodies(t *testing.T, newDriver func() SnapshotBucket) {
	t.Helper()

	src := newDriver()
	id := startUpload(t, src)
	sendPart(t, src, id, firstPart, "lost")

	dst := restored(t, src, newDriver(), snapshot.Options{})

	parts, err := dst.ListParts(context.Background(), mpBucket, mpKey, id)
	requireNoError(t, err, "ListParts after a metadata-only restore")

	if len(parts) != 0 {
		t.Fatalf("parts after a metadata-only restore = %+v, want none", parts)
	}

	completeUpload(t, dst, id, []storagedriver.UploadPart{sendPart(t, dst, id, firstPart, "again")}, "again")
}

func testMultipartAbortRestored(t *testing.T, newDriver func() SnapshotBucket) {
	t.Helper()

	ctx := context.Background()
	src := newDriver()
	id := startUpload(t, src)
	dst := restored(t, src, newDriver(), snapshot.Options{IncludeBodies: true})

	requireNoError(t, dst.AbortMultipartUpload(ctx, mpBucket, mpKey, id), "AbortMultipartUpload after restore")

	if _, err := dst.ListParts(ctx, mpBucket, mpKey, id); !cerrors.IsNotFound(err) {
		t.Fatalf("ListParts of an aborted upload = %v, want NotFound", err)
	}
}

// testMultipartWhileUploading takes snapshots while clients send parts. It is
// for -race.
func testMultipartWhileUploading(t *testing.T, d SnapshotBucket) {
	t.Helper()

	ctx := context.Background()
	id := startUpload(t, d)

	var wg sync.WaitGroup

	for w := range mpWriters {
		wg.Go(func() {
			for p := range mpParts {
				if _, err := d.UploadPart(ctx, mpBucket, mpKey, id, w*mpParts+p+1, []byte("part")); err != nil {
					t.Errorf("UploadPart: %v", err)
				}
			}
		})
	}

	for range mpParts {
		if _, err := snapshottest.Take(ctx, d, snapshot.Options{IncludeBodies: true}); err != nil {
			t.Errorf("snapshot: %v", err)
		}
	}

	wg.Wait()

	parts, err := d.ListParts(ctx, mpBucket, mpKey, id)
	requireNoError(t, err, "ListParts")

	if len(parts) != mpWriters*mpParts {
		t.Fatalf("%d parts, want %d", len(parts), mpWriters*mpParts)
	}
}

func startUpload(t *testing.T, d SnapshotBucket) string {
	t.Helper()

	mustCreateBucket(t, d, mpBucket)

	up, err := d.CreateMultipartUpload(context.Background(), mpBucket, mpKey, contentTypeText)
	requireNoError(t, err, "CreateMultipartUpload")

	return up.UploadID
}

func sendPart(t *testing.T, d SnapshotBucket, id string, n int, data string) storagedriver.UploadPart {
	t.Helper()

	p, err := d.UploadPart(context.Background(), mpBucket, mpKey, id, n, []byte(data))
	requireNoError(t, err, "UploadPart")

	return *p
}

func restored(t *testing.T, src, dst SnapshotBucket, o snapshot.Options) SnapshotBucket {
	t.Helper()

	ctx := context.Background()

	seg, err := snapshottest.Take(ctx, src, o)
	requireNoError(t, err, "snapshot")
	requireNoError(t, dst.Restore(ctx, seg), "restore")

	return dst
}

// completeUpload completes the upload and checks the object it makes.
func completeUpload(t *testing.T, d SnapshotBucket, id string, parts []storagedriver.UploadPart, want string) {
	t.Helper()

	ctx := context.Background()
	requireNoError(t, d.CompleteMultipartUpload(ctx, mpBucket, mpKey, id, parts), "CompleteMultipartUpload after restore")

	obj, err := d.GetObject(ctx, mpBucket, mpKey)
	requireNoError(t, err, "GetObject of the completed upload")

	if !bytes.Equal(obj.Data, []byte(want)) || obj.Info.ContentType != contentTypeText {
		t.Fatalf("object = %q (%s), want %q (%s)", obj.Data, obj.Info.ContentType, want, contentTypeText)
	}
}
