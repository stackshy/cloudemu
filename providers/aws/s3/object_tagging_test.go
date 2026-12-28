package s3

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestObjectVersionTagging: each version keeps its own tags, over a restore
// and when an older version becomes the current one.
func TestObjectVersionTagging(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	requireNoError(t, m.CreateBucket(ctx, "b"))
	requireNoError(t, m.SetVersioningStatus(ctx, "b", "Enabled"))

	var ids []string

	for _, n := range []string{"one", "two"} {
		requireNoError(t, m.PutObject(ctx, "b", "k", []byte(n), "", nil))
		requireNoError(t, m.PutObjectTagging(ctx, "b", "k", map[string]string{"n": n}))

		info, err := m.HeadObject(ctx, "b", "k")
		requireNoError(t, err)

		ids = append(ids, info.VersionID)
	}

	want := func(m *Mock, versionID, value string) {
		t.Helper()

		tags, err := m.GetObjectVersionTagging(ctx, "b", "k", versionID)
		requireNoError(t, err)
		assertEqual(t, value, tags["n"])
	}

	want(m, ids[0], "one")
	want(m, ids[1], "two")
	requireNoError(t, m.PutObjectVersionTagging(ctx, "b", "k", ids[0], map[string]string{"n": "old"}))
	want(m, "", "two")

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))
	want(restored, ids[0], "old")

	requireNoError(t, m.DeleteObject(ctx, "b", "k"))

	chain, err := m.ListObjectVersions(ctx, "b", driver.ListOptions{})
	requireNoError(t, err)

	marker := ""

	for i := range chain.Versions {
		if chain.Versions[i].DeleteMarker {
			marker = chain.Versions[i].VersionID
		}
	}

	_, err = m.GetObjectVersionTagging(ctx, "b", "k", marker)
	assertEqual(t, driver.S3ReasonDeleteMarker, cerrors.ReasonOf(err))

	for _, id := range []string{marker, ids[1]} {
		_, _, err = m.DeleteObjectVersion(ctx, "b", "k", id)
		requireNoError(t, err)
	}

	want(m, "", "old")
	requireNoError(t, m.DeleteObjectVersionTagging(ctx, "b", "k", ids[0]))
	want(m, "", "")
}

// TestLockKeepsTags: a lock change rebuilds the current object and must not
// lose its tags.
func TestLockKeepsTags(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	requireNoError(t, m.CreateBucket(ctx, "b"))
	requireNoError(t, m.EnableObjectLock(ctx, "b"))
	requireNoError(t, m.PutObject(ctx, "b", "k", []byte("x"), "", nil))
	requireNoError(t, m.PutObjectTagging(ctx, "b", "k", map[string]string{"n": "one"}))
	requireNoError(t, m.PutObjectLegalHold(ctx, "b", "k", "", true))

	tags, err := m.GetObjectTagging(ctx, "b", "k")
	requireNoError(t, err)
	assertEqual(t, "one", tags["n"])
}

// TestRestoreOldVersionTags: older builds stored tags on the current object
// only. After a restore its version has them too.
func TestRestoreOldVersionTags(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	requireNoError(t, m.CreateBucket(ctx, "b"))
	requireNoError(t, m.SetVersioningStatus(ctx, "b", "Enabled"))
	requireNoError(t, m.PutObject(ctx, "b", "k", []byte("one"), "", nil))
	requireNoError(t, m.PutObject(ctx, "b", "k", []byte("two"), "", nil))
	requireNoError(t, m.PutObjectTagging(ctx, "b", "k", map[string]string{"n": "two"}))

	bkt, _ := m.buckets.Get("b")
	requireNoError(t, bkt.vers.Mutate(func(vs *versionState) error {
		for _, v := range vs.versions["k"] {
			v.tags = nil
		}

		return nil
	}))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	current, err := restored.HeadObject(ctx, "b", "k")
	requireNoError(t, err)

	chain, err := restored.ListObjectVersions(ctx, "b", driver.ListOptions{})
	requireNoError(t, err)
	assertEqual(t, 2, len(chain.Versions))

	for i := range chain.Versions {
		want := ""
		if chain.Versions[i].VersionID == current.VersionID {
			want = "two"
		}

		tags, err := restored.GetObjectVersionTagging(ctx, "b", "k", chain.Versions[i].VersionID)
		requireNoError(t, err)
		assertEqual(t, want, tags["n"])
	}
}
