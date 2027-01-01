package gcp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
)

// TestBucketReportsItsProjectNumber: a bucket and the project entities of its
// ACL carry the number of the project, the one the resource manager shows.
func TestBucketReportsItsProjectNumber(t *testing.T) {
	ctx := context.Background()
	p := gcpprovider.New(config.WithGCPProjects("demo"))

	if err := p.GCS.CreateBucket(ctx, "numbered"); err != nil {
		t.Fatal(err)
	}

	owner, err := p.GCS.BucketProject(ctx, "numbered")
	if err != nil {
		t.Fatal(err)
	}

	number := p.ResourceManager.NumberForID(owner)

	meta, err := p.GCS.BucketAttrsGCS(ctx, "numbered")
	if err != nil || number == "" || meta.ProjectNumber != number {
		t.Fatalf("bucket project number = %q (%v), want %q of %s", meta.ProjectNumber, err, number, owner)
	}

	for _, predefined := range []string{"", "publicRead"} {
		if predefined != "" {
			if err := p.GCS.ApplyPredefinedACLGCS(ctx, "numbered", "bucket", "", predefined); err != nil {
				t.Fatal(err)
			}
		}

		acl, err := p.GCS.ListACLGCS(ctx, "numbered", "bucket", "")
		if err != nil || !strings.Contains(string(acl), `"project-owners-`+number+`"`) ||
			!strings.Contains(string(acl), `"projectNumber":"`+number+`"`) {
			t.Errorf("acl %q = %s (%v), want entity and number %s", predefined, acl, err, number)
		}
	}
}
