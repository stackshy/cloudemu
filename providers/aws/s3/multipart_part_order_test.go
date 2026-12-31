package s3

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestCompleteMultipartPartOrder: the parts have to be listed in ascending
// order, each once. A refused call keeps the upload.
func TestCompleteMultipartPartOrder(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	requireNoError(t, m.CreateBucket(ctx, "b"))

	up, err := m.CreateMultipartUpload(ctx, "b", "k", "")
	requireNoError(t, err)

	for n, data := range map[int]string{1: "a", 2: "b"} {
		_, err = m.UploadPart(ctx, "b", "k", up.UploadID, n, []byte(data))
		requireNoError(t, err)
	}

	for _, parts := range [][]driver.UploadPart{{{PartNumber: 2}, {PartNumber: 1}}, {{PartNumber: 1}, {PartNumber: 1}}} {
		err = m.CompleteMultipartUpload(ctx, "b", "k", up.UploadID, parts)
		assertEqual(t, "InvalidPartOrder", cerrors.ReasonOf(err))
	}

	requireNoError(t, m.CompleteMultipartUpload(ctx, "b", "k", up.UploadID, []driver.UploadPart{{PartNumber: 1}, {PartNumber: 2}}))

	obj, err := m.GetObject(ctx, "b", "k")
	requireNoError(t, err)
	assertEqual(t, "ab", string(obj.Data))
}
