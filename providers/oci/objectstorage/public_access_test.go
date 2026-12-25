package objectstorage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
)

// TestAllowAnonymousRead: a public bucket serves anonymous reads by its
// publicAccessType, and a private or missing bucket answers not found.
func TestAllowAnonymousRead(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	for name, access := range map[string]string{
		"private":   objectstorage.AccessNone,
		"read":      objectstorage.AccessObjectRead,
		"read-only": objectstorage.AccessObjectReadWithoutList,
	} {
		_, err := m.CreateBucketWith(ctx, objectstorage.BucketSpec{
			Name: name, CompartmentID: testCompartment, PublicAccessType: access,
		})
		require.NoError(t, err)
	}

	cases := []struct {
		bucket  string
		list    bool
		allowed bool
	}{
		{"private", false, false},
		{"private", true, false},
		{"read", false, true},
		{"read", true, true},
		{"read-only", false, true},
		{"read-only", true, false},
		{"missing", false, false},
	}

	for _, c := range cases {
		err := m.AllowAnonymousRead(ctx, c.bucket, c.list)
		if c.allowed {
			assert.NoError(t, err, "%s list=%v", c.bucket, c.list)
			continue
		}

		assert.True(t, cerrors.IsNotFound(err), "%s list=%v: %v", c.bucket, c.list, err)
	}

	// Making the bucket private again takes effect at once.
	private := objectstorage.AccessNone
	_, err := m.UpdateBucket(ctx, "read", objectstorage.BucketUpdate{PublicAccessType: &private})
	require.NoError(t, err)
	assert.True(t, cerrors.IsNotFound(m.AllowAnonymousRead(ctx, "read", false)))
}
