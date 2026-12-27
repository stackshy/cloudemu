package ecr

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func layerDigest(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// requireException asserts err carries the ECR exception name exc.
func requireException(t *testing.T, err error, exc string) {
	t.Helper()

	require.Error(t, err)

	var ex interface{ ECRException() string }
	require.ErrorAs(t, err, &ex)
	assert.Equal(t, exc, ex.ECRException())
}

func TestLayerUploadSession(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")

	id, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	off, err := m.LayerUploadStatus(ctx, "app", id)
	require.NoError(t, err)
	assert.Zero(t, off)

	off, err = m.UploadLayerPart(ctx, "app", id, 0, []byte("hello "))
	require.NoError(t, err)
	assert.Equal(t, int64(6), off)

	off, err = m.UploadLayerPart(ctx, "app", id, noRangeStart, []byte("wor"))
	require.NoError(t, err)
	assert.Equal(t, int64(9), off)

	// A chunk that does not start at the current offset is refused and the
	// session keeps its bytes.
	off, err = m.UploadLayerPart(ctx, "app", id, 4, []byte("x"))
	requireException(t, err, excInvalidLayerPart)
	assert.Equal(t, int64(9), off)

	data := []byte("hello world")
	size, err := m.CompleteLayerUpload(ctx, "app", id, layerDigest(data), []byte("ld"))
	require.NoError(t, err)
	assert.Equal(t, int64(len(data)), size)

	got, err := m.GetBlob(ctx, "app", layerDigest(data))
	require.NoError(t, err)
	assert.Equal(t, data, got)

	n, err := m.StatBlob(ctx, "app", layerDigest(data))
	require.NoError(t, err)
	assert.Equal(t, int64(len(data)), n)

	// The session is gone once completed.
	_, err = m.LayerUploadStatus(ctx, "app", id)
	requireException(t, err, excUploadNotFound)
}

func TestLayerUploadErrors(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")
	createTestRepo(t, m, "other")

	_, err := m.StartLayerUpload(ctx, "missing")
	requireException(t, err, excRepositoryNotFound)

	id, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	// A session belongs to the repository that opened it.
	_, err = m.UploadLayerPart(ctx, "other", id, noRangeStart, []byte("x"))
	requireException(t, err, excUploadNotFound)
	_, err = m.LayerUploadStatus(ctx, "other", id)
	requireException(t, err, excUploadNotFound)
	requireException(t, m.CancelLayerUpload(ctx, "other", id), excUploadNotFound)
	_, err = m.CompleteLayerUpload(ctx, "other", id, layerDigest(nil), nil)
	requireException(t, err, excUploadNotFound)

	_, err = m.UploadLayerPart(ctx, "app", "no-such-id", noRangeStart, []byte("x"))
	requireException(t, err, excUploadNotFound)

	// A digest that does not match ends the session.
	_, err = m.UploadLayerPart(ctx, "app", id, noRangeStart, []byte("abc"))
	require.NoError(t, err)
	_, err = m.CompleteLayerUpload(ctx, "app", id, layerDigest([]byte("abd")), nil)
	requireException(t, err, excInvalidLayer)
	_, err = m.LayerUploadStatus(ctx, "app", id)
	requireException(t, err, excUploadNotFound)

	// Cancel discards a session.
	id2, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)
	require.NoError(t, m.CancelLayerUpload(ctx, "app", id2))
	requireException(t, m.CancelLayerUpload(ctx, "app", id2), excUploadNotFound)

	// A repository deleted mid-upload ends its sessions.
	id3, err := m.StartLayerUpload(ctx, "other")
	require.NoError(t, err)
	require.NoError(t, m.DeleteRepository(ctx, "other", true))
	_, err = m.CompleteLayerUpload(ctx, "other", id3, layerDigest(nil), nil)
	requireException(t, err, excUploadNotFound)
}

func TestBlobStoreAndMount(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "src")
	createTestRepo(t, m, "dst")

	data := []byte("layer")
	d := layerDigest(data)

	_, err := m.PutBlob(ctx, "src", layerDigest([]byte("other")), data)
	requireException(t, err, excInvalidLayer)

	_, err = m.PutBlob(ctx, "nope", d, data)
	requireException(t, err, excRepositoryNotFound)

	_, err = m.PutBlob(ctx, "src", d, data)
	require.NoError(t, err)

	_, err = m.GetBlob(ctx, "dst", d)
	requireException(t, err, excLayersNotFound)
	_, err = m.StatBlob(ctx, "nope", d)
	requireException(t, err, excRepositoryNotFound)

	missing, err := m.MissingBlobs(ctx, "dst", []string{d, "sha256:zz"})
	require.NoError(t, err)
	assert.Equal(t, []string{d, "sha256:zz"}, missing)

	_, err = m.MissingBlobs(ctx, "nope", []string{d})
	requireException(t, err, excRepositoryNotFound)

	_, err = m.MountBlob(ctx, "dst", "src", "sha256:zz")
	requireException(t, err, excLayersNotFound)
	_, err = m.MountBlob(ctx, "dst", "nope", d)
	requireException(t, err, excLayersNotFound)
	_, err = m.MountBlob(ctx, "nope", "src", d)
	requireException(t, err, excRepositoryNotFound)

	size, err := m.MountBlob(ctx, "dst", "src", d)
	require.NoError(t, err)
	assert.Equal(t, int64(len(data)), size)

	missing, err = m.MissingBlobs(ctx, "dst", []string{d})
	require.NoError(t, err)
	assert.Empty(t, missing)

	// Deleting a repository drops its blobs; a re-created repository is empty.
	require.NoError(t, m.DeleteRepository(ctx, "dst", true))
	createTestRepo(t, m, "dst")
	_, err = m.GetBlob(ctx, "dst", d)
	requireException(t, err, excLayersNotFound)
}

// countingMonitoring counts RepositoryPullCount data points.
type countingMonitoring struct {
	mondriver.Monitoring
	mu    sync.Mutex
	pulls int
}

func (c *countingMonitoring) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, d := range data {
		if d.MetricName == "RepositoryPullCount" {
			c.pulls++
		}
	}

	return nil
}

// TestLookupImage checks the pull-free lookup reports precise errors and
// records no RepositoryPullCount, while GetImage still does.
func TestLookupImage(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mon := &countingMonitoring{}
	m.SetMonitoring(mon)
	createTestRepo(t, m, "app")

	_, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "app", Tag: "v1", Manifest: `{"schemaVersion":2}`})
	require.NoError(t, err)

	img, err := m.LookupImage(ctx, "app", "v1")
	require.NoError(t, err)
	assert.Equal(t, []string{"v1"}, img.Tags)

	_, err = m.LookupImage(ctx, "app", "v2")
	requireException(t, err, excImageNotFound)
	_, err = m.LookupImage(ctx, "nope", "v1")
	requireException(t, err, excRepositoryNotFound)
	assert.Zero(t, mon.pulls)

	_, err = m.GetImage(ctx, "app", "v1")
	require.NoError(t, err)
	assert.Equal(t, 1, mon.pulls)
}

// TestSnapshotBlobsWithAssets checks layer bytes are captured only when the
// snapshot includes assets, and that an open upload goes on after a restore:
// with its bytes, or from the start when they were left out.
func TestSnapshotBlobsWithAssets(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	createTestRepo(t, src, "app")

	data := []byte("layer bytes")
	_, err := src.PutBlob(ctx, "app", layerDigest(data), data)
	require.NoError(t, err)

	require.NoError(t, snapshottest.KeepsSaved(ctx, src))

	id, err := src.StartLayerUpload(ctx, "app")
	require.NoError(t, err)
	_, err = src.UploadLayerPart(ctx, "app", id, 0, []byte("half "))
	require.NoError(t, err)

	whole := []byte("half a layer")

	withAssets, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, withAssets))

	got, err := dst.GetBlob(ctx, "app", layerDigest(data))
	require.NoError(t, err)
	assert.Equal(t, data, got)

	_, err = dst.CompleteLayerUpload(ctx, "app", id, layerDigest(whole), whole[5:])
	require.NoError(t, err)
	got, err = dst.GetBlob(ctx, "app", layerDigest(whole))
	require.NoError(t, err)
	assert.Equal(t, whole, got)

	without, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)
	assert.NotContains(t, string(without.State), `"blobs"`)

	bare, _ := newTestMock()
	require.NoError(t, bare.Restore(ctx, without))

	_, err = bare.GetBlob(ctx, "app", layerDigest(data))
	requireException(t, err, excLayersNotFound)

	size, err := bare.LayerUploadStatus(ctx, "app", id)
	require.NoError(t, err)
	assert.Zero(t, size, "an upload saved without its bytes starts again")
	_, err = bare.CompleteLayerUpload(ctx, "app", id, layerDigest(whole), whole)
	require.NoError(t, err)

	// A restored repository still accepts new blobs.
	_, err = bare.PutBlob(ctx, "app", layerDigest(data), data)
	require.NoError(t, err)
}

// TestConcurrentLayerUploads runs parallel sessions across repositories; run
// under -race it checks the session store and blob writes are safe.
func TestConcurrentLayerUploads(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "aa")
	createTestRepo(t, m, "bb")

	const workers = 8

	var wg sync.WaitGroup

	errs := make(chan error, workers)

	for i := range workers {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			repo := []string{"aa", "bb"}[i%2]
			chunk := []byte(fmt.Sprintf("worker-%d-", i))

			id, err := m.StartLayerUpload(ctx, repo)
			if err != nil {
				errs <- err
				return
			}

			var full []byte

			for range 4 {
				if _, err := m.UploadLayerPart(ctx, repo, id, noRangeStart, chunk); err != nil {
					errs <- err
					return
				}

				full = append(full, chunk...)
			}

			if _, err := m.CompleteLayerUpload(ctx, repo, id, layerDigest(full), nil); err != nil {
				errs <- err
				return
			}

			if _, err := m.GetBlob(ctx, repo, layerDigest(full)); err != nil {
				errs <- err
			}
		}(i)
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}
}

// TestUploadSessionsEndWithTheirRepository checks a session opened before a
// repository was deleted (or before a restore of a snapshot without it) cannot
// complete into a new repository of the same name.
func TestUploadSessionsEndWithTheirRepository(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")
	createTestRepo(t, m, "keep")

	id, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	other, err := m.StartLayerUpload(ctx, "keep")
	require.NoError(t, err)

	require.NoError(t, m.DeleteRepository(ctx, "app", true))
	createTestRepo(t, m, "app")

	_, err = m.CompleteLayerUpload(ctx, "app", id, layerDigest(nil), nil)
	requireException(t, err, excUploadNotFound)

	// Another repository's session is untouched by the delete.
	_, err = m.LayerUploadStatus(ctx, "keep", other)
	require.NoError(t, err)

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	late, err := m.StartLayerUpload(ctx, "keep")
	require.NoError(t, err)
	require.NoError(t, m.Restore(ctx, snap))

	_, err = m.LayerUploadStatus(ctx, "keep", other)
	require.NoError(t, err, "the snapshot holds this session")

	_, err = m.LayerUploadStatus(ctx, "keep", late)
	requireException(t, err, excUploadNotFound)
}

// TestUploadSessionsExpire checks a session expires uploadSessionTTL after it
// started, for every operation on it, and that expired sessions are purged.
func TestUploadSessionsExpire(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()
	createTestRepo(t, m, "app")

	ids := make([]string, 4)
	for i := range ids {
		id, err := m.StartLayerUpload(ctx, "app")
		require.NoError(t, err)

		ids[i] = id
	}

	fc.Advance(uploadSessionTTL - time.Second)

	_, err := m.UploadLayerPart(ctx, "app", ids[0], noRangeStart, []byte("x"))
	require.NoError(t, err, "a session is alive just before its TTL")

	fc.Advance(time.Second)

	_, err = m.UploadLayerPart(ctx, "app", ids[0], noRangeStart, []byte("y"))
	requireException(t, err, excUploadNotFound)
	_, err = m.LayerUploadStatus(ctx, "app", ids[1])
	requireException(t, err, excUploadNotFound)
	_, err = m.CompleteLayerUpload(ctx, "app", ids[2], layerDigest(nil), nil)
	requireException(t, err, excUploadNotFound)
	requireException(t, m.CancelLayerUpload(ctx, "app", ids[3]), excUploadNotFound)

	// Starting a new session purges every expired one.
	fresh, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)
	assert.Equal(t, 1, m.uploads.Len())

	_, err = m.LayerUploadStatus(ctx, "app", fresh)
	require.NoError(t, err)
}

// TestCompleteChecksTheLiveRepository covers the window between a session
// ending and its blob being stored: a repository replaced in that window
// (delete and re-create of the same name) does not receive the blob.
func TestCompleteChecksTheLiveRepository(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")

	id, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	// Replace the repository without going through DeleteRepository, as a
	// delete and re-create racing with this upload would.
	m.mu.Lock()
	old, _ := m.repos.Get("app")
	replaced := *old
	replaced.blobs = newBlobStore()
	m.repos.Set("app", &replaced)
	m.mu.Unlock()

	data := []byte("late layer")
	_, err = m.CompleteLayerUpload(ctx, "app", id, layerDigest(data), data)
	requireException(t, err, excUploadNotFound)

	_, err = m.GetBlob(ctx, "app", layerDigest(data))
	requireException(t, err, excLayersNotFound)
}

// TestSnapshotPurgesExpiredUploads checks expired sessions are dropped by a
// snapshot, so abandoned upload buffers do not live forever.
func TestSnapshotPurgesExpiredUploads(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()
	createTestRepo(t, m, "app")

	_, err := m.StartLayerUpload(ctx, "app")
	require.NoError(t, err)

	fc.Advance(uploadSessionTTL)

	_, err = snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)
	assert.Zero(t, m.uploads.Len())
}

// TestUploadStartRacesDelete runs StartLayerUpload against DeleteRepository
// and CreateRepository of the same name. Under -race it guards the lock order
// (registry lock, then the session store) and checks no session outlives the
// repository instance that opened it.
func TestUploadStartRacesDelete(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")

	const rounds = 200

	var wg sync.WaitGroup

	wg.Add(2)

	go func() {
		defer wg.Done()

		for range rounds {
			_ = m.DeleteRepository(ctx, "app", true)
			_, _ = m.CreateRepository(ctx, driver.RepositoryConfig{Name: "app"})
		}
	}()

	go func() {
		defer wg.Done()

		data := []byte("x")

		for range rounds {
			id, err := m.StartLayerUpload(ctx, "app")
			if err != nil {
				continue
			}

			_, _ = m.CompleteLayerUpload(ctx, "app", id, layerDigest(data), data)
		}
	}()

	wg.Wait()

	m.mu.Lock()
	defer m.mu.Unlock()

	live, _ := m.repos.Get("app")
	for _, s := range m.uploads.All() {
		assert.Same(t, live.blobs, s.blobs, "a session belongs to a repository instance that no longer exists")
	}
}

// pushBlobImage stores the given blobs and an image manifest that references
// them (config first), tagged tag. It returns the manifest digest.
func pushBlobImage(t *testing.T, m *Mock, repo, tag string, config []byte, layers ...[]byte) string {
	t.Helper()

	ctx := context.Background()

	_, err := m.PutBlob(ctx, repo, layerDigest(config), config)
	require.NoError(t, err)

	manifest := `{"schemaVersion":2,"config":{"digest":"` + layerDigest(config) + `"},"layers":[`

	for i, l := range layers {
		_, err := m.PutBlob(ctx, repo, layerDigest(l), l)
		require.NoError(t, err)

		if i > 0 {
			manifest += ","
		}

		manifest += `{"digest":"` + layerDigest(l) + `"}`
	}

	img, err := m.PutImage(ctx, &driver.ImageManifest{Repository: repo, Tag: tag, Manifest: manifest + "]}"})
	require.NoError(t, err)

	return img.Digest
}

// TestDeleteImageReleasesUnreferencedBlobs checks deleting an image drops the
// blobs only it referenced, and keeps blobs another image references and
// blobs no image references yet (an upload whose manifest is not pushed).
func TestDeleteImageReleasesUnreferencedBlobs(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")

	shared, onlyOld, onlyNew := []byte("shared layer"), []byte("old layer"), []byte("new layer")
	oldCfg, newCfg := []byte(`{"v":1}`), []byte(`{"v":2}`)

	oldDigest := pushBlobImage(t, m, "app", "v1", oldCfg, shared, onlyOld)
	pushBlobImage(t, m, "app", "v2", newCfg, shared, onlyNew)

	pending := []byte("uploaded, manifest not pushed yet")
	_, err := m.PutBlob(ctx, "app", layerDigest(pending), pending)
	require.NoError(t, err)

	// Removing one of two tags keeps the image and its blobs.
	_, err = m.PutImage(ctx, &driver.ImageManifest{Repository: "app", Tag: "also-v1", Digest: oldDigest})
	require.NoError(t, err)
	require.NoError(t, m.DeleteImage(ctx, "app", "also-v1"))

	missing, err := m.MissingBlobs(ctx, "app", []string{layerDigest(onlyOld), layerDigest(oldCfg)})
	require.NoError(t, err)
	assert.Empty(t, missing, "a tag delete that leaves the image keeps its blobs")

	require.NoError(t, m.DeleteImage(ctx, "app", oldDigest))

	missing, err = m.MissingBlobs(ctx, "app", []string{
		layerDigest(onlyOld), layerDigest(oldCfg), layerDigest(shared), layerDigest(onlyNew),
		layerDigest(newCfg), layerDigest(pending),
	})
	require.NoError(t, err)
	assert.Equal(t, []string{layerDigest(onlyOld), layerDigest(oldCfg)}, missing)
}

func TestPresignedBlobDownloadAndExpiry(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()
	createTestRepo(t, m, "team/app")

	data := []byte("layer-bytes-for-presign")
	digest := layerDigest(data)
	_, err := m.PutBlob(ctx, "team/app", digest, data)
	require.NoError(t, err)

	// Validation and lookup errors.
	_, _, err = m.PresignBlobDownload(ctx, "123", "team/app", digest)
	require.True(t, cerrors.IsInvalidArgument(err))

	_, _, err = m.PresignBlobDownload(ctx, "999999999999", "team/app", digest)
	requireException(t, err, excRepositoryNotFound)

	_, _, err = m.PresignBlobDownload(ctx, "", "InvalidRepo", digest)
	require.True(t, cerrors.IsInvalidArgument(err))

	_, _, err = m.PresignBlobDownload(ctx, "", "team/app", "sha256:bad")
	require.True(t, cerrors.IsInvalidArgument(err))

	_, _, err = m.PresignBlobDownload(ctx, "", "missing", digest)
	requireException(t, err, excRepositoryNotFound)

	_, _, err = m.PresignBlobDownload(ctx, "", "team/app", layerDigest([]byte("other")))
	requireException(t, err, excLayersNotFound)

	// Valid presign & boundary checks around defaultDownloadURLTTL (3600s).
	path, query, err := m.PresignBlobDownload(ctx, m.opts.AccountID, "team/app", digest)
	require.NoError(t, err)
	assert.Contains(t, path, "/prod-us-east-1-starport-layer-bucket/"+m.opts.AccountID+"/team/app/blobs/"+digest)

	got, err := m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, query)
	require.NoError(t, err)
	assert.Equal(t, data, got)

	fc.Advance(defaultDownloadURLTTL - time.Second)
	got, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, query)
	require.NoError(t, err)
	assert.Equal(t, data, got)

	// Exact expiry boundary fails.
	fc.Advance(time.Second)
	_, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, query)
	require.True(t, cerrors.IsPermissionDenied(err))

	// Reset clock before expiry to test parameter tampering.
	fc.Set(time.Date(2025, 1, 1, 0, 1, 0, 0, time.UTC))

	tamper := func(k, v string) url.Values {
		cp := make(url.Values, len(query))
		for key, vals := range query {
			cp[key] = append([]string(nil), vals...)
		}
		cp.Set(k, v)
		return cp
	}

	_, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, tamper("X-Amz-Signature", "00"))
	require.True(t, cerrors.IsPermissionDenied(err))
	_, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, tamper("X-Amz-Expires", "7200"))
	require.True(t, cerrors.IsPermissionDenied(err))
	_, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "team/app", digest, tamper("X-Amz-Algorithm", "AWS4-HMAC-SHA512"))
	require.True(t, cerrors.IsPermissionDenied(err))
	_, err = m.GetSignedBlob(ctx, "us-west-2", m.opts.AccountID, "team/app", digest, query)
	require.True(t, cerrors.IsPermissionDenied(err))
	_, err = m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "other/app", digest, query)
	require.True(t, cerrors.IsPermissionDenied(err))
}

// A pull may be in flight while a snapshot is loaded: signing and verifying read
// the key that Restore replaces (run with -race).
func TestPresignConcurrentWithRestore(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "app")

	data := []byte("raced-blob")
	digest := layerDigest(data)
	_, err := m.PutBlob(ctx, "app", digest, data)
	require.NoError(t, err)

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	done := make(chan error, 1)

	go func() {
		for range 50 {
			if rerr := m.Restore(ctx, raw); rerr != nil {
				done <- rerr
				return
			}
		}

		done <- nil
	}()

	// Restore keeps the same key and may briefly empty the repository, so only
	// a signature mismatch is wrong here.
	for range 50 {
		_, query, perr := m.PresignBlobDownload(ctx, "", "app", digest)
		if perr != nil {
			continue
		}

		_, gerr := m.GetSignedBlob(ctx, "us-east-1", m.opts.AccountID, "app", digest, query)
		assert.False(t, cerrors.IsPermissionDenied(gerr), "signature rejected: %v", gerr)
	}

	require.NoError(t, <-done)
}

func TestPresignedBlobSnapshotPreservesKey(t *testing.T) {
	ctx := context.Background()
	m1, _ := newTestMock()
	createTestRepo(t, m1, "app")

	data := []byte("persisted-blob")
	digest := layerDigest(data)
	_, err := m1.PutBlob(ctx, "app", digest, data)
	require.NoError(t, err)

	_, query, err := m1.PresignBlobDownload(ctx, "", "app", digest)
	require.NoError(t, err)

	raw, err := snapshottest.Take(ctx, m1, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	m2, _ := newTestMock()
	require.NoError(t, m2.Restore(ctx, raw))

	got, err := m2.GetSignedBlob(ctx, "us-east-1", m2.opts.AccountID, "app", digest, query)
	require.NoError(t, err)
	assert.Equal(t, data, got)
}
