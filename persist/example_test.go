package persist_test

import (
	"context"
	"fmt"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
)

// Example saves an AWS provider's state and restores it into a fresh one,
// the way docs/persistence.md shows. SnapshotServices fails when a provider
// struct has a service without a snapshot tag.
func Example() {
	ctx := context.Background()

	src := cloudemu.NewAWS()
	if err := src.S3.CreateBucket(ctx, "photos"); err != nil {
		fmt.Println(err)
		return
	}

	services, err := src.SnapshotServices()
	if err != nil {
		fmt.Println(err)
		return
	}

	snap, err := persist.ExportAll(ctx, map[string]persist.Services{"aws": services}, persist.Options{IncludeAssets: true})
	if err != nil {
		fmt.Println(err)
		return
	}

	fresh := cloudemu.NewAWS()

	targets, err := fresh.SnapshotServices()
	if err != nil {
		fmt.Println(err)
		return
	}

	if err := persist.RestoreAll(ctx, &snap, map[string]persist.Services{"aws": targets}); err != nil {
		fmt.Println(err)
		return
	}

	buckets, err := fresh.S3.ListBuckets(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}

	for _, b := range buckets {
		fmt.Println(b.Name)
	}

	// Output: photos
}
