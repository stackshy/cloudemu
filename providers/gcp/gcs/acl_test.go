package gcs

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACLSnapshotRestoreKeepsBucketDefaultAndObjectACLs(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	require.NoError(t, src.CreateBucket(ctx, "bucket"))
	_, err := src.SetACLGCS(ctx, "bucket", aclScopeDefaultObject, "", aclModeInsert, []byte(`{"entity":"allUsers","role":"READER"}`))
	require.NoError(t, err)
	require.NoError(t, src.PutObject(ctx, "bucket", "o", []byte("x"), "text/plain", nil))
	_, err = src.SetACLGCS(ctx, "bucket", aclScopeBucket, "", aclModeInsert, []byte(`{"entity":"user-a@x.com","role":"WRITER"}`))
	require.NoError(t, err)

	// Emptying a bucket ACL must survive the round-trip as empty, not revert to
	// the projectPrivate default.
	require.NoError(t, src.CreateBucket(ctx, "empty"))
	require.NoError(t, src.ReplaceACLGCS(ctx, "empty", aclScopeBucket, "", []byte(`[]`)))

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, snap))

	for scope, want := range map[string]string{aclScopeBucket: "user-a@x.com", aclScopeDefaultObject: "allUsers"} {
		raw, lerr := dst.ListACLGCS(ctx, "bucket", scope, "")
		require.NoError(t, lerr)
		assert.Contains(t, string(raw), want, scope)
	}

	raw, err := dst.ListACLGCS(ctx, "bucket", aclScopeObject, "o")
	require.NoError(t, err)
	assert.Contains(t, string(raw), "allUsers")

	raw, err = dst.ListACLGCS(ctx, "empty", aclScopeBucket, "")
	require.NoError(t, err)
	assert.JSONEq(t, `[]`, string(raw))
}

func TestACLRejectedWhileUBLAEnabled(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket"))

	on := true
	require.NoError(t, m.SetBucketIAMConfigGCS(ctx, "bucket", &on, ""))

	_, err := m.ListACLGCS(ctx, "bucket", aclScopeBucket, "")
	require.Error(t, err)

	_, err = m.PutObjectGCS(ctx, "bucket", "o", []byte("x"), "text/plain", nil,
		&driver.GCSObjectAttrs{PredefinedACL: "publicRead"}, driver.GCSPrecondition{})
	require.Error(t, err)

	// A plain write on a UBLA bucket works and carries no legacy ACL.
	require.NoError(t, m.PutObject(ctx, "bucket", "o", []byte("x"), "text/plain", nil))
}

func TestListObjectACLOfOneGeneration(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bucket"))
	require.NoError(t, m.SetBucketVersioning(ctx, "bucket", true))

	put := func(predefined string) int64 {
		info, err := m.PutObjectGCS(ctx, "bucket", "o", []byte("x"), "", nil,
			&driver.GCSObjectAttrs{PredefinedACL: predefined}, driver.GCSPrecondition{})
		require.NoError(t, err)

		return info.Generation
	}

	public, private := put(predPublicRead), put(predPrivate)

	raw, err := m.ListObjectACLGCS(ctx, "bucket", "o", public)
	require.NoError(t, err)
	assert.Contains(t, string(raw), entityAllUsers)

	raw, err = m.ListObjectACLGCS(ctx, "bucket", "o", private)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), entityAllUsers)

	_, err = m.ListObjectACLGCS(ctx, "bucket", "o", private+1)
	assert.True(t, cerrors.IsNotFound(err), "unknown generation: %v", err)

	_, err = m.ListObjectACLGCS(ctx, "nope", "o", public)
	assert.True(t, cerrors.IsNotFound(err), "unknown bucket: %v", err)
}

func TestACLProjectEntityByID(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetProjectNumbers(func(id string) string { return map[string]string{"demo-123": "555"}[id] })
	require.NoError(t, m.CreateBucket(ctx, "bucket"))

	raw, err := m.SetACLGCS(ctx, "bucket", aclScopeBucket, "", aclModeInsert,
		[]byte(`{"entity":"project-viewers-demo-123","role":"READER"}`))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"projectNumber":"555"`)

	require.NoError(t, m.ReplaceACLGCS(ctx, "bucket", aclScopeDefaultObject, "",
		[]byte(`[{"entity":"project-editors-demo-123","role":"READER"}]`)))

	raw, err = m.ListACLGCS(ctx, "bucket", aclScopeDefaultObject, "")
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"projectNumber":"555"`)
}
