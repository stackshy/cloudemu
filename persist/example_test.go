package persist_test

import (
	"bytes"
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

	frozen, err := persist.Freeze(ctx, map[string]persist.Services{"aws": services},
		persist.Options{IncludeBodies: true}, nil, 0) // no clock: there is no time limit
	if err != nil {
		fmt.Println(err)
		return
	}

	var bundle bytes.Buffer // or a file
	if err := frozen.WriteBundle(ctx, &bundle); err != nil {
		fmt.Println(err)
		return
	}

	fresh := cloudemu.NewAWS()

	targets, err := fresh.SnapshotServices()
	if err != nil {
		fmt.Println(err)
		return
	}

	if _, err := persist.RestoreBundle(ctx, &bundle, map[string]persist.Services{"aws": targets}, nil); err != nil {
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
