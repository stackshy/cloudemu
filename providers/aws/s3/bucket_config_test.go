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

// TestPutBucketConfigRefusesAMalformedPolicy: a policy document that is not a
// JSON object carrying a Statement is refused with MalformedPolicy, and the
// policy stored before it stays as it was.
func TestPutBucketConfigRefusesAMalformedPolicy(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.CreateBucket(ctx, "b"))

	stored := []byte(`{"Version":"2012-10-17","Statement":[]}`)
	requireNoError(t, m.PutBucketConfig(ctx, "b", configPolicy, stored))

	for _, body := range [][]byte{
		[]byte("this is not json"),
		[]byte(`["not","an","object"]`),
		[]byte(`{"Version":"2012-10-17"}`),
	} {
		var ce *cerrors.Error

		err := m.PutBucketConfig(ctx, "b", configPolicy, body)
		if !errors.As(err, &ce) || ce.Reason != "MalformedPolicy" {
			t.Errorf("PutBucketConfig(%q) = %v, want MalformedPolicy", body, err)
		}
	}

	got, err := m.GetBucketConfig(ctx, "b", configPolicy)
	requireNoError(t, err)
	assertEqual(t, string(stored), string(got))
}
