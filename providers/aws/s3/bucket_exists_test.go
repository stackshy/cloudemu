package s3

import (
	"context"
	"testing"
)

func TestBucketExistsAcrossRegions(t *testing.T) {
	ctx := context.Background()
	names := NewNameReservation()

	east := newTestMock()
	west := newTestMock()
	east.SetNameReservation(names)
	west.SetNameReservation(names)

	if west.BucketExists("shared") {
		t.Fatal("bucket reported before creation")
	}

	if err := east.CreateBucket(ctx, "shared"); err != nil {
		t.Fatal(err)
	}

	if !east.BucketExists("shared") || !west.BucketExists("shared") {
		t.Fatal("bucket created in one region must be visible to the other through the shared namespace")
	}

	if err := east.DeleteBucket(ctx, "shared"); err != nil {
		t.Fatal(err)
	}

	if west.BucketExists("shared") {
		t.Fatal("deleted bucket still reported")
	}

	lone := newTestMock()
	if lone.BucketExists("shared") {
		t.Fatal("unwired mock reported a missing bucket")
	}
}
