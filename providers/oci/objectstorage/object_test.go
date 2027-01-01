package objectstorage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestObjectReadConditions(t *testing.T) {
	ctx := t.Context()
	m := newMock(t)
	newBucket(t, m, "b")
	require.NoError(t, m.SetBucketVersioning(ctx, "b", true))
	require.NoError(t, m.PutObject(ctx, "b", "k", []byte("one"), "text/plain", nil))

	first, err := m.HeadObject(ctx, "b", "k")
	require.NoError(t, err)
	require.NoError(t, m.PutObject(ctx, "b", "k", []byte("two"), "text/plain", nil))

	now, err := m.HeadObject(ctx, "b", "k")
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		version     string
		cond        driver.OCIReadConditions
		notModified bool
		refused     bool
	}{
		"none":                 {},
		"if-match":             {cond: driver.OCIReadConditions{IfMatch: now.ETag}},
		"if-match any":         {cond: driver.OCIReadConditions{IfMatch: "*"}},
		"if-match stale":       {cond: driver.OCIReadConditions{IfMatch: first.ETag}, refused: true},
		"if-none-match":        {cond: driver.OCIReadConditions{IfNoneMatch: first.ETag}},
		"if-none-match any":    {cond: driver.OCIReadConditions{IfNoneMatch: "*"}, notModified: true},
		"if-none-match hit":    {cond: driver.OCIReadConditions{IfNoneMatch: now.ETag}, notModified: true},
		"if-match goes before": {cond: driver.OCIReadConditions{IfMatch: first.ETag, IfNoneMatch: now.ETag}, refused: true},
		"old version":          {version: first.VersionID, cond: driver.OCIReadConditions{IfMatch: first.ETag}},
	} {
		t.Run(name, func(t *testing.T) {
			head, headErr := m.HeadObjectIf(ctx, "b", "k", tc.version, tc.cond)
			got, err := m.GetObjectIf(ctx, "b", "k", tc.version, tc.cond)

			if tc.refused {
				assert.Equal(t, cerrors.Message(err), cerrors.Message(headErr))
				assert.Equal(t, driver.OCIReasonETagMismatch, cerrors.ReasonOf(err))

				at, ok := cerrors.DetailOf[driver.OCIObjectRead](err)
				assert.True(t, ok)
				assert.Equal(t, now.ETag, at.Info.ETag)

				return
			}

			require.NoError(t, err)
			require.NoError(t, headErr)
			assert.Equal(t, tc.notModified, got.NotModified)
			assert.Equal(t, tc.notModified, head.NotModified)
			assert.Nil(t, head.Data)
			assert.Equal(t, tc.version == "", got.Details != nil)

			want := map[bool]string{true: "one", false: "two"}[tc.version != ""]
			if tc.notModified {
				want = ""
			}

			assert.Equal(t, want, string(got.Data))
		})
	}

	_, err = m.GetObjectIf(ctx, "b", "none", "", driver.OCIReadConditions{IfMatch: "x"})
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}
