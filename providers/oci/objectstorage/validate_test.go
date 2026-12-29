package objectstorage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func errOf[T any](_ T, err error) error { return err }

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()
	newBucket(t, m, testBucket)

	const badMD5 = `the Content-MD5 "bad" does not match the MD5 of the request body`

	target := driver.OCICopySpec{
		SourceBucket: testBucket, SourceObject: "a", DestinationRegion: "us-ashburn-1", DestinationBucket: testBucket, DestinationObject: "b",
	}
	noRegion, elsewhere, foreign := target, target, target
	noRegion.DestinationRegion = ""
	elsewhere.DestinationRegion = "eu-frankfurt-1"
	foreign.DestinationNamespace = "other"

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"bucket without a compartment", errOf(m.CreateBucketWith(ctx, driver.OCIBucketSpec{Name: "b"})), "compartmentId is required"},
		{"bucket to another namespace", errOf(m.UpdateBucket(ctx, testBucket, driver.OCIBucketUpdate{Namespace: "other"})),
			"moving a bucket to another namespace is not emulated; namespace must be " + m.Namespace()},
		{"object with a wrong digest", errOf(m.PutObjectWith(ctx, testBucket, "a", []byte("x"), driver.OCIPutOptions{ContentMD5: "bad"})),
			badMD5},
		{"upload without an object", errOf(m.CreateMultipartUploadWith(ctx, testBucket, driver.OCIMultipartUploadSpec{})), "object is required"},
		{"part without an upload", errOf(m.UploadOCIPart(ctx, testBucket, "a", driver.OCIPartSpec{PartNumber: 1}, nil)), "uploadId is required"},
		{"part with a wrong digest", errOf(m.UploadOCIPart(ctx, testBucket, "a",
			driver.OCIPartSpec{UploadID: "u", PartNumber: 1, ContentMD5: "bad"}, []byte("x"))), badMD5},
		{"commit without an upload", m.CommitOCIUpload(ctx, testBucket, "a", "", nil), "uploadId is required"},
		{"commit of a part without its etag", m.CommitOCIUpload(ctx, testBucket, "a", "u", []driver.UploadPart{{PartNumber: 2}}),
			"partsToCommit part 2 needs the etag UploadPart returned"},
		{"copy without a region", m.CopyObjectWith(ctx, noRegion),
			"sourceObjectName, destinationRegion, destinationBucket and destinationObjectName are required"},
		{"copy to another region", m.CopyObjectWith(ctx, elsewhere),
			"cross-region copy is not emulated; destinationRegion must be us-ashburn-1"},
		{"copy to another namespace", m.CopyObjectWith(ctx, foreign),
			"cross-namespace copy is not emulated; destinationNamespace must be " + m.Namespace()},
		{"tier without a name", m.UpdateObjectStorageTier(ctx, testBucket, "a", ""), "objectName and storageTier are required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

func TestCheckNamespace(t *testing.T) {
	m := newMock(t)

	require.NoError(t, m.CheckNamespace(t.Context(), m.Namespace()))

	err := m.CheckNamespace(t.Context(), "other")
	assert.Equal(t, cerrors.NotFound, cerrors.GetCode(err))
	assert.Equal(t, "namespace other not found", cerrors.Message(err))
}

func TestDefaultContentType(t *testing.T) {
	m := newMock(t)
	newBucket(t, m, testBucket)

	require.NoError(t, m.PutObject(t.Context(), testBucket, "a", []byte("x"), "", nil))

	info, err := m.HeadObject(t.Context(), testBucket, "a")
	require.NoError(t, err)
	assert.Equal(t, "application/octet-stream", info.ContentType)
}
