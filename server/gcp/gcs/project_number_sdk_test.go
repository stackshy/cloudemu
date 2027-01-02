package gcs_test

import (
	"context"
	"strconv"
	"testing"

	"cloud.google.com/go/storage"
)

// projectOwners is the ACL entity of the owners of the bucket's project.
func projectOwners(t *testing.T, ctx context.Context, bkt *storage.BucketHandle) storage.ACLEntity {
	t.Helper()

	attrs, err := bkt.Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	return storage.ACLEntity("project-owners-" + strconv.FormatUint(attrs.ProjectNumber, 10))
}
