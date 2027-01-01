package s3

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestRefusals(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name:    "unknown versioning status",
			Call:    func() error { return m.SetVersioningStatus(ctx, "ghost", "On") },
			Reason:  "IllegalVersioningConfigurationException",
			Message: "the versioning status must be Enabled or Suspended",
		},
		{
			Name: "unknown restore tier",
			Call: func() error {
				_, err := m.RestoreObject(ctx, "ghost", "k", "", driver.RestoreRequest{Tier: "Fast"})
				return err
			},
			Reason:  reasonMalformedXML,
			Message: "The XML you provided was not well-formed or did not validate against our published schema",
		},
	})
}

func TestDefaultContentType(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.CreateBucket(ctx, "bucket"))
	requireNoError(t, m.PutObject(ctx, "bucket", "plain", []byte("x"), "", nil))

	up, err := m.CreateMultipartUpload(ctx, "bucket", "parts", "")
	requireNoError(t, err)

	part, err := m.UploadPart(ctx, "bucket", "parts", up.UploadID, 1, []byte("x"))
	requireNoError(t, err)
	requireNoError(t, m.CompleteMultipartUpload(ctx, "bucket", "parts", up.UploadID, []driver.UploadPart{*part}))

	for _, key := range []string{"plain", "parts"} {
		info, err := m.HeadObject(ctx, "bucket", key)
		requireNoError(t, err)
		assertEqual(t, "binary/octet-stream", info.ContentType)
	}
}
