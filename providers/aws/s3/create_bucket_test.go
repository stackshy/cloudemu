package s3

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestCreateBucketWithOptionsRefusesBadNames(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, name := range []string{"ab", "Upper-Case", "under_score", "-lead", "a..b", "10.0.0.1"} {
		err := m.CreateBucketWithOptions(ctx, name, driver.CreateBucketOptions{})
		if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != "The specified bucket is not valid." {
			t.Errorf("CreateBucketWithOptions(%q) = %v, want InvalidBucketName", name, err)
		}
	}

	if err := m.CreateBucketWithOptions(ctx, "good-name.1", driver.CreateBucketOptions{}); err != nil {
		t.Errorf("a valid name: %v", err)
	}

	// CreateBucket of the Go API still takes any name.
	if err := m.CreateBucket(ctx, "Under_Score"); err != nil {
		t.Errorf("CreateBucket: %v", err)
	}
}
