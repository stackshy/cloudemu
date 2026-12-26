package objectstorage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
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
		_, err := m.CreateBucketWith(ctx, driver.OCIBucketSpec{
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
	_, err := m.UpdateBucket(ctx, "read", driver.OCIBucketUpdate{PublicAccessType: &private})
	require.NoError(t, err)
	assert.True(t, cerrors.IsNotFound(m.AllowAnonymousRead(ctx, "read", false)))
}

// TestNotFoundCodes: a missing bucket, or one an anonymous caller may not
// read, and a missing object have their own reasons. Both stay portable
// not-found errors.
func TestNotFoundCodes(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	for name, access := range map[string]string{"private": objectstorage.AccessNone, "read": objectstorage.AccessObjectRead} {
		_, err := m.CreateBucketWith(ctx, driver.OCIBucketSpec{Name: name, CompartmentID: testCompartment, PublicAccessType: access})
		require.NoError(t, err)
	}

	_, getErr := m.GetObject(ctx, "read", "nope")
	_, headErr := m.HeadObject(ctx, "read", "nope")
	_, missingBucketErr := m.GetObject(ctx, "missing", "a.txt")

	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"anonymous read of a private bucket": {m.AllowAnonymousRead(ctx, "private", false), driver.OCIReasonBucketMissing},
		"anonymous read of a missing bucket": {m.AllowAnonymousRead(ctx, "missing", false), driver.OCIReasonBucketMissing},
		"GetObject of a missing object":      {getErr, driver.OCIReasonObjectMissing},
		"HeadObject of a missing object":     {headErr, driver.OCIReasonObjectMissing},
		"GetObject in a missing bucket":      {missingBucketErr, driver.OCIReasonBucketMissing},
		"DeleteObject of a missing object":   {m.DeleteObject(ctx, "read", "nope"), driver.OCIReasonObjectMissing},
		"DeleteBucket of a missing bucket":   {m.DeleteBucket(ctx, "missing"), driver.OCIReasonBucketMissing},
	} {
		assert.Equal(t, c.want, cerrors.ReasonOf(c.err), name)
		assert.True(t, cerrors.IsNotFound(c.err), "%s: %v is not a portable not-found error", name, c.err)
	}
}
