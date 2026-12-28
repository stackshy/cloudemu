package gcs

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeStorageEngine is an in-memory config.StorageEngine used to assert that
// object bytes flow through the engine seam when one is wired.
type fakeStorageEngine struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newFakeStorageEngine() *fakeStorageEngine {
	return &fakeStorageEngine{data: make(map[string][]byte)}
}

func (f *fakeStorageEngine) refKey(ref config.StorageRef) string {
	return ref.Bucket + "/" + ref.Key + "/" + ref.Version
}

//nolint:gocritic // obj is the by-value DTO defined by the StorageEngine contract
func (f *fakeStorageEngine) Put(_ context.Context, obj config.StorageObject) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := make([]byte, len(obj.Data))
	copy(cp, obj.Data)
	f.data[f.refKey(config.StorageRef{Bucket: obj.Bucket, Key: obj.Key, Version: obj.Version})] = cp

	return nil
}

func (f *fakeStorageEngine) Get(_ context.Context, ref config.StorageRef) (config.StorageObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	b, ok := f.data[f.refKey(ref)]
	if !ok {
		return config.StorageObject{}, assert.AnError
	}

	cp := make([]byte, len(b))
	copy(cp, b)

	return config.StorageObject{Bucket: ref.Bucket, Key: ref.Key, Data: cp}, nil
}

func (f *fakeStorageEngine) Delete(_ context.Context, ref config.StorageRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.data, f.refKey(ref))

	return nil
}

func (f *fakeStorageEngine) Copy(ctx context.Context, dst, src config.StorageRef) error {
	obj, err := f.Get(ctx, src)
	if err != nil {
		return err
	}

	return f.Put(ctx, config.StorageObject{Bucket: dst.Bucket, Key: dst.Key, Version: dst.Version, Data: obj.Data})
}

// count returns how many writes of an object the engine holds.
func (f *fakeStorageEngine) count(bucket, key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for k := range f.data {
		if strings.HasPrefix(k, f.refKey(config.StorageRef{Bucket: bucket, Key: key})) {
			n++
		}
	}

	return n
}

func newEngineMock(eng config.StorageEngine) *Mock {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(clk),
		config.WithRegion("us-central1"),
		config.WithProjectID("test-project"),
		config.WithStorageEngine(eng),
	)

	return New(opts)
}

func TestStorageEnginePutGetRoundTrip(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := newEngineMock(eng)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	body := []byte("hello engine")
	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", body, "text/plain", map[string]string{"x": "y"}))

	// Bytes live in the engine; the in-memory object drops its Data copy.
	require.Equal(t, 1, eng.count("bucket1", "k1"))

	bkt, ok := m.buckets.Get("bucket1")
	require.True(t, ok)
	obj, ok := bkt.objects.Get("k1")
	require.True(t, ok)
	_, stored := obj.Data.Stored()
	assert.True(t, stored)
	assert.Equal(t, int64(len(body)), obj.Size)

	got, err := m.GetObject(ctx, "bucket1", "k1")
	require.NoError(t, err)
	assert.Equal(t, body, got.Data)
	assert.Equal(t, int64(len(body)), got.Info.Size)
	assert.Equal(t, "text/plain", got.Info.ContentType)
}

func TestStorageEngineHeadAndListReportSize(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := newEngineMock(eng)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	body := []byte("sized-bytes")
	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", body, "application/octet-stream", nil))

	head, err := m.HeadObject(ctx, "bucket1", "k1")
	require.NoError(t, err)
	assert.Equal(t, int64(len(body)), head.Size)

	list, err := m.ListObjects(ctx, "bucket1", driver.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.Objects, 1)
	assert.Equal(t, int64(len(body)), list.Objects[0].Size)
}

func TestStorageEngineCopyRoutesBytes(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := newEngineMock(eng)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	body := []byte("copy-me")
	require.NoError(t, m.PutObject(ctx, "bucket1", "src", body, "text/plain", nil))

	require.NoError(t, m.CopyObject(ctx, "bucket1", "dst", driver.CopySource{Bucket: "bucket1", Key: "src"}))
	require.Equal(t, 1, eng.count("bucket1", "dst"))

	bkt, _ := m.buckets.Get("bucket1")
	dst, ok := bkt.objects.Get("dst")
	require.True(t, ok)
	_, stored := dst.Data.Stored()
	assert.True(t, stored)
	assert.Equal(t, int64(len(body)), dst.Size)

	got, err := m.GetObject(ctx, "bucket1", "dst")
	require.NoError(t, err)
	assert.Equal(t, body, got.Data)
}

func TestStorageEngineDeleteRemovesBytes(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := newEngineMock(eng)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", []byte("bye"), "text/plain", nil))
	require.Equal(t, 1, eng.count("bucket1", "k1"))

	require.NoError(t, m.DeleteObject(ctx, "bucket1", "k1"))
	assert.Equal(t, 1, eng.count("bucket1", "k1"), "a soft-deleted object keeps its bytes")

	require.NoError(t, m.SetBucketSoftDeletePolicyGCS(ctx, "bucket1", 0))
	require.NoError(t, m.PutObject(ctx, "bucket1", "k2", []byte("bye"), "text/plain", nil))
	require.NoError(t, m.DeleteObject(ctx, "bucket1", "k2"))
	assert.Zero(t, eng.count("bucket1", "k2"))

	require.NoError(t, m.DeleteBucket(ctx, "bucket1"))
	assert.Zero(t, eng.count("bucket1", "k1"), "the bucket takes its soft-deleted objects along")
}

func TestStorageEngineMultipartRoutesBytes(t *testing.T) {
	ctx := context.Background()
	eng := newFakeStorageEngine()
	m := newEngineMock(eng)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	up, err := m.CreateMultipartUpload(ctx, "bucket1", "big", "text/plain")
	require.NoError(t, err)

	p1, err := m.UploadPart(ctx, "bucket1", "big", up.UploadID, 1, []byte("part-one-"))
	require.NoError(t, err)
	p2, err := m.UploadPart(ctx, "bucket1", "big", up.UploadID, 2, []byte("part-two"))
	require.NoError(t, err)

	require.NoError(t, m.CompleteMultipartUpload(ctx, "bucket1", "big", up.UploadID,
		[]driver.UploadPart{{PartNumber: 1, ETag: p1.ETag}, {PartNumber: 2, ETag: p2.ETag}}))

	want := []byte("part-one-part-two")
	require.Equal(t, 1, eng.count("bucket1", "big"))

	bkt, _ := m.buckets.Get("bucket1")
	obj, ok := bkt.objects.Get("big")
	require.True(t, ok)
	_, stored := obj.Data.Stored()
	assert.True(t, stored)
	assert.Equal(t, int64(len(want)), obj.Size)

	got, err := m.GetObject(ctx, "bucket1", "big")
	require.NoError(t, err)
	assert.Equal(t, want, got.Data)
}

// TestStorageRefNamespaceNamesTheProject stores objects of two projects on one
// engine: a bucket's bytes are under the project that owns it, also when a
// request names another project than the provider's own.
func TestStorageRefNamespaceNamesTheProject(t *testing.T) {
	ctx := t.Context()
	eng := new(enginetest.Recorder).Storage()

	put := func(ctx context.Context, m *Mock, bucket, body string) {
		require.NoError(t, m.CreateBucket(ctx, bucket))
		require.NoError(t, m.PutObject(ctx, bucket, "k", []byte(body), "text/plain", nil))
	}

	a := New(config.NewOptions(config.WithProjectID("project-a"), config.WithStorageEngine(eng)))
	b := New(config.NewOptions(config.WithProjectID("project-b"), config.WithStorageEngine(eng)))

	put(ctx, a, "shared", "a")
	put(scope.WithProject(ctx, "project-c"), a, "other", "c")
	put(ctx, b, "shared", "b")

	require.NoError(t, a.CopyObject(ctx, "other", "copy", driver.CopySource{Bucket: "shared", Key: "k"}))

	assert.ElementsMatch(t, []config.StorageRef{
		{Namespace: "gcp/gcs/project-a", Bucket: "shared", Key: "k"},
		{Namespace: "gcp/gcs/project-b", Bucket: "shared", Key: "k"},
		{Namespace: "gcp/gcs/project-c", Bucket: "other", Key: "k"},
		{Namespace: "gcp/gcs/project-c", Bucket: "other", Key: "copy"},
	}, eng.Objects())

	require.NoError(t, b.DeleteObject(ctx, "shared", "k"))

	for bucket, key := range map[string]string{"shared": "k", "other": "copy"} {
		obj, err := a.GetObject(ctx, bucket, key)
		require.NoError(t, err)
		assert.Equal(t, "a", string(obj.Data))
	}
}
