package s3

import (
	"context"
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestGetBucketConfigNotFound: a bucket without the document and a missing
// bucket are both NotFound, but only the first is ErrNoBucketConfig.
func TestGetBucketConfigNotFound(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.CreateBucket(ctx, "b"))

	if _, err := m.GetBucketConfig(ctx, "b", "cors"); !errors.Is(err, driver.ErrNoBucketConfig) {
		t.Errorf("unset document = %v, want ErrNoBucketConfig", err)
	}

	if _, err := m.GetBucketConfig(ctx, "missing", "cors"); !cerrors.IsNotFound(err) || errors.Is(err, driver.ErrNoBucketConfig) {
		t.Errorf("missing bucket = %v, want NotFound for the bucket", err)
	}

	requireNoError(t, m.PutBucketConfig(ctx, "b", "cors", []byte("<C/>")))

	body, err := m.GetBucketConfig(ctx, "b", "cors")
	requireNoError(t, err)
	assertEqual(t, "<C/>", string(body))
}
