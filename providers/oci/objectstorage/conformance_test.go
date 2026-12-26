package objectstorage_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// TestMultipartSnapshotConformance checks that an uncommitted multipart upload
// survives a snapshot and restore.
func TestMultipartSnapshotConformance(t *testing.T) {
	drivertest.RunMultipartSnapshotConformance(t, func() drivertest.SnapshotBucket {
		return newMock(t)
	})
}
