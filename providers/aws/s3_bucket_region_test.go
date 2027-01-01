package aws_test

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestS3AccountBuckets: each region lists the buckets of all of them and says
// which region has one, also after a restore.
func TestS3AccountBuckets(t *testing.T) {
	ctx := t.Context()
	east, west := twoRegions(t)

	if err := west.S3.CreateBucket(ctx, "west-bucket"); err != nil {
		t.Fatal(err)
	}

	check := func(state string, east, west driver.AccountBuckets) {
		t.Helper()

		for _, tc := range []struct {
			from  driver.AccountBuckets
			other string
		}{{east, "us-west-2"}, {west, ""}} {
			all, err := tc.from.ListAccountBuckets(ctx)
			if err != nil || len(all) != 1 || all[0].Name != "west-bucket" || all[0].Region != "us-west-2" || all[0].CreatedAt == "" {
				t.Errorf("%s: ListAccountBuckets = %+v, %v", state, all, err)
			}

			if region, err := tc.from.BucketInOtherRegion(ctx, "west-bucket"); region != tc.other || (cerrors.ReasonOf(err) == "PermanentRedirect") != (tc.other != "") {
				t.Errorf("%s: BucketInOtherRegion = %q, %v, want %q", state, region, err, tc.other)
			}
		}
	}

	check("created", east.S3, west.S3)

	seg, err := snapshottest.Take(ctx, west.S3, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	newEast, newWest := twoRegions(t)
	if err := newWest.S3.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	check("restored", newEast.S3, newWest.S3)

	err = west.S3.CreateBucketWithOptions(ctx, "other-bucket", driver.CreateBucketOptions{Region: "eu-west-1"})
	if got := cerrors.ReasonOf(err); got != "IllegalLocationConstraintException" {
		t.Errorf("a bucket for another region: %v", err)
	}
}
