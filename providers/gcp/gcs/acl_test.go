package gcs

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACLSnapshotRestoreKeepsBucketDefaultAndObjectACLs(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	require.NoError(t, src.CreateBucket(ctx, "b"))
	_, err := src.SetACLGCS(ctx, "b", aclScopeDefaultObject, "", aclModeInsert, []byte(`{"entity":"allUsers","role":"READER"}`))
	require.NoError(t, err)
	require.NoError(t, src.PutObject(ctx, "b", "o", []byte("x"), "text/plain", nil))
	_, err = src.SetACLGCS(ctx, "b", aclScopeBucket, "", aclModeInsert, []byte(`{"entity":"user-a@x.com","role":"WRITER"}`))
	require.NoError(t, err)

	// Emptying a bucket ACL must survive the round-trip as empty, not revert to
	// the projectPrivate default.
	require.NoError(t, src.CreateBucket(ctx, "empty"))
	require.NoError(t, src.ReplaceACLGCS(ctx, "empty", aclScopeBucket, "", []byte(`[]`)))

	snap, err := src.Snapshot(ctx, true)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, snap))

	for scope, want := range map[string]string{aclScopeBucket: "user-a@x.com", aclScopeDefaultObject: "allUsers"} {
		raw, lerr := dst.ListACLGCS(ctx, "b", scope, "")
		require.NoError(t, lerr)
		assert.Contains(t, string(raw), want, scope)
	}

	raw, err := dst.ListACLGCS(ctx, "b", aclScopeObject, "o")
	require.NoError(t, err)
	assert.Contains(t, string(raw), "allUsers")

	raw, err = dst.ListACLGCS(ctx, "empty", aclScopeBucket, "")
	require.NoError(t, err)
	assert.JSONEq(t, `[]`, string(raw))
}

func TestACLRejectedWhileUBLAEnabled(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "b"))

	on := true
	require.NoError(t, m.SetBucketIAMConfigGCS(ctx, "b", &on, ""))

	_, err := m.ListACLGCS(ctx, "b", aclScopeBucket, "")
	require.Error(t, err)

	_, err = m.PutObjectGCS(ctx, "b", "o", []byte("x"), "text/plain", nil,
		&driver.GCSObjectAttrs{PredefinedACL: "publicRead"}, driver.GCSPrecondition{})
	require.Error(t, err)

	// A plain write on a UBLA bucket works and carries no legacy ACL.
	require.NoError(t, m.PutObject(ctx, "b", "o", []byte("x"), "text/plain", nil))
}
