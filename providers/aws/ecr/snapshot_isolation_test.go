package ecr

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	if _, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "repo", Tags: map[string]string{"env": "before"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "repo", Tag: "v1", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		_, scanErr := m.StartImageScan(ctx, "repo", "v1")

		return errors.Join(
			scanErr,
			m.TagImage(ctx, "repo", "v1", "v2"),
			m.TagRepository(ctx, "repo", map[string]string{"env": "after"}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
