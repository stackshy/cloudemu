package gcs

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stretchr/testify/require"
)

func TestCreateBucketInvalidName(t *testing.T) {
	for _, name := range []string{"", "a", "ab", "A_B", "-abc", "abc_", "a b", strings.Repeat("a", 64), strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 111) + "a", "goog-test", "my-google-test", "my-g00gle-test", "192.168.5.4"} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			requireCode(t, m.CreateBucket(context.Background(), name), cerrors.InvalidArgument)
			buckets, err := m.ListBuckets(context.Background())
			require.NoError(t, err)
			require.Empty(t, buckets)
		})
	}
}
