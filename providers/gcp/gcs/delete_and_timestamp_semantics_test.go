package gcs

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDeleteBucketRefusesNoncurrentVersions checks that a bucket with no live
// objects but retained noncurrent versions still refuses deletion.
func TestDeleteBucketRefusesNoncurrentVersions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.SetBucketVersioning(ctx, "bucket1", true))

	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", []byte("v1"), "text/plain", nil))
	require.NoError(t, m.PutObject(ctx, "bucket1", "k1", []byte("v2"), "text/plain", nil))

	// Deleting the live object archives the current generation as noncurrent, so
	// no live object remains but a noncurrent version does.
	require.NoError(t, m.DeleteObject(ctx, "bucket1", "k1"))

	err := m.DeleteBucket(ctx, "bucket1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not empty")
}

// TestUpdateObjectBumpsUpdatedNotCreated checks that a metadata-only patch
// advances the object's updated time while leaving timeCreated fixed.
func TestUpdateObjectBumpsUpdatedNotCreated(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	clk := m.opts.Clock.(*config.FakeClock)

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))

	created, err := m.PutObjectGCS(ctx, "bucket1", "k1", []byte("data"), "text/plain", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)
	require.Equal(t, created.Created, created.LastModified, "a fresh write has equal created and updated")

	clk.Advance(time.Hour)

	val := "bar"
	patched, err := m.UpdateObjectGCS(ctx, "bucket1", "k1", driver.GCSObjectUpdate{
		Metadata: map[string]*string{"foo": &val},
	}, driver.GCSPrecondition{})
	require.NoError(t, err)

	assert.Equal(t, created.Created, patched.Created, "timeCreated must stay fixed on a metadata patch")
	assert.Greater(t, patched.LastModified, created.LastModified, "updated must advance")
	assert.NotEqual(t, patched.Created, patched.LastModified, "updated must differ from created after patch")
}

// TestDeleteGenerationPreconditionsUseTarget checks that a delete addressed to
// an archived generation evaluates its preconditions against that generation,
// not against the live object.
func TestDeleteGenerationPreconditionsUseTarget(t *testing.T) {
	ctx := context.Background()

	ptr := func(n int64) *int64 { return &n }

	tests := []struct {
		name    string
		pre     func(archived, live int64) driver.GCSPrecondition
		wantErr bool
	}{
		{name: "archived metageneration matches", pre: func(_, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfMetagenerationMatch: ptr(2)}
		}},
		{name: "live metageneration does not match", wantErr: true, pre: func(_, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfMetagenerationMatch: ptr(1)}
		}},
		{name: "archived metageneration is excluded", wantErr: true, pre: func(_, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfMetagenerationNotMatch: ptr(2)}
		}},
		{name: "archived generation matches", pre: func(archived, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfGenerationMatch: &archived}
		}},
		{name: "live generation does not match", wantErr: true, pre: func(_, live int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfGenerationMatch: &live}
		}},
		{name: "zero not-match means a live version", pre: func(_, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfGenerationNotMatch: ptr(0)}
		}},
		{name: "zero means no live version", wantErr: true, pre: func(_, _ int64) driver.GCSPrecondition {
			return driver.GCSPrecondition{IfGenerationMatch: ptr(0)}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			require.NoError(t, m.CreateBucket(ctx, "bucket1"))
			require.NoError(t, m.SetBucketVersioning(ctx, "bucket1", true))

			archived, err := m.PutObjectGCS(ctx, "bucket1", "k1", []byte("v1"), "", nil, nil, driver.GCSPrecondition{})
			require.NoError(t, err)

			cache := "max-age=10"
			_, err = m.UpdateObjectGCS(ctx, "bucket1", "k1", driver.GCSObjectUpdate{CacheControl: &cache}, driver.GCSPrecondition{})
			require.NoError(t, err)

			live, err := m.PutObjectGCS(ctx, "bucket1", "k1", []byte("v2"), "", nil, nil, driver.GCSPrecondition{})
			require.NoError(t, err)

			gen := archived.Generation
			err = m.DeleteObjectGCS(ctx, "bucket1", "k1", &gen, tt.pre(gen, live.Generation))

			_, headErr := m.HeadObjectGCS(ctx, "bucket1", "k1", &gen)

			if tt.wantErr {
				var preErr *driver.GCSPreconditionError
				require.ErrorAs(t, err, &preErr)
				require.NoError(t, headErr, "a failed precondition must keep the generation")
			} else {
				require.NoError(t, err)
				requireCode(t, headErr, cerrors.NotFound)
			}

			_, err = m.HeadObjectGCS(ctx, "bucket1", "k1", nil)
			require.NoError(t, err, "the live object must survive")
		})
	}
}

// TestDeleteGenerationZeroMatchWithoutLiveVersion checks that
// ifGenerationMatch=0 passes when only noncurrent versions exist.
func TestDeleteGenerationZeroMatchWithoutLiveVersion(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket1"))
	require.NoError(t, m.SetBucketVersioning(ctx, "bucket1", true))

	info, err := m.PutObjectGCS(ctx, "bucket1", "k1", []byte("v1"), "", nil, nil, driver.GCSPrecondition{})
	require.NoError(t, err)
	require.NoError(t, m.DeleteObject(ctx, "bucket1", "k1"))

	zero := int64(0)
	require.NoError(t, m.DeleteObjectGCS(ctx, "bucket1", "k1", &info.Generation, driver.GCSPrecondition{IfGenerationMatch: &zero}))
}
