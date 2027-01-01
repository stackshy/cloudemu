package objectstorage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *objectstorage.Mock) error
	}{
		{"put", "storage.Put", func(m *objectstorage.Mock) error {
			return m.PutObject(ctx, testBucket, "new", []byte("x"), "text/plain", nil)
		}},
		{"get", "storage.Get", func(m *objectstorage.Mock) error {
			_, err := m.GetObject(ctx, testBucket, "a")

			return err
		}},
		{"copy", "storage.Copy", func(m *objectstorage.Mock) error {
			return m.CopyObject(ctx, testBucket, "new", driver.CopySource{Bucket: testBucket, Key: "a"})
		}},
		{"rename", "storage.Copy", func(m *objectstorage.Mock) error {
			_, err := m.RenameObject(ctx, testBucket, "a", "new")

			return err
		}},
		{"delete", "storage.Delete", func(m *objectstorage.Mock) error { return m.DeleteObject(ctx, testBucket, "a") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := newEngineMock(t, rec.Storage())
			newBucket(t, m, testBucket)
			newBucket(t, m, "bucket-b")
			require.NoError(t, m.PutObject(ctx, testBucket, "a", []byte("hello"), "text/plain", nil))
			require.NoError(t, m.PutObject(ctx, testBucket, "b", []byte("hello"), "text/plain", nil))

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				if _, err := m.HeadObject(ctx, testBucket, "b"); err != nil {
					return err
				}

				return m.PutObject(ctx, "bucket-b", "other", []byte("y"), "text/plain", nil)
			})
		})
	}
}

// TestStorageEngineFailureLeavesTheBucketUnchanged proves a write whose engine
// call fails changes no record: the old object stays readable and no new one
// is listed.
func TestStorageEngineFailureLeavesTheBucketUnchanged(t *testing.T) {
	ctx := context.Background()

	for name, op := range map[string]func(m *objectstorage.Mock) error{
		"put": func(m *objectstorage.Mock) error {
			return m.PutObject(ctx, testBucket, "new", []byte("x"), "text/plain", nil)
		},
		"copy": func(m *objectstorage.Mock) error {
			return m.CopyObject(ctx, testBucket, "new", driver.CopySource{Bucket: testBucket, Key: "a"})
		},
		"rename": func(m *objectstorage.Mock) error {
			_, err := m.RenameObject(ctx, testBucket, "a", "new")

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng := newFakeStorageEngine()
			m := newEngineMock(t, eng)
			newBucket(t, m, testBucket)
			require.NoError(t, m.PutObject(ctx, testBucket, "a", []byte("hello"), "text/plain", nil))

			eng.err = assert.AnError
			require.Error(t, op(m))

			eng.err = nil

			list, err := m.ListObjects(ctx, testBucket, driver.ListOptions{})
			require.NoError(t, err)
			require.Len(t, list.Objects, 1)
			assert.Equal(t, "a", list.Objects[0].Key)

			got, err := m.GetObject(ctx, testBucket, "a")
			require.NoError(t, err)
			assert.Equal(t, []byte("hello"), got.Data)
		})
	}
}
