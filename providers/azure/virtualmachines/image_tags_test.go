package virtualmachines_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestUpdateImageTagsNilEmptyAndReplace(t *testing.T) {
	ctx := context.Background()
	m := virtualmachines.New(config.NewOptions())

	img, err := m.CreateImage(ctx, driver.ImageConfig{
		Name:     "img-1",
		OSDiskID: "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/os-disk-1",
		OSType:   "Linux", OSState: "Generalized",
		Tags: map[string]string{
			"keep":                    "me",
			"cloudemu:azureImageName": "img-1",
			"cloudemu:azureRG":        "rg-1",
		},
	})
	if err != nil {
		t.Fatalf("CreateImage: %v", err)
	}

	// nil tags: preserve existing user tags and cloudemu: bookkeeping tags.
	got, err := m.UpdateImageTags(ctx, img.ID, nil)
	if err != nil {
		t.Fatalf("UpdateImageTags(nil): %v", err)
	}
	if got.Tags["keep"] != "me" {
		t.Errorf("after nil update: keep=%q, want %q", got.Tags["keep"], "me")
	}
	if got.Tags["cloudemu:azureImageName"] != "img-1" || got.Tags["cloudemu:azureRG"] != "rg-1" {
		t.Errorf("after nil update: internal tags lost: %v", got.Tags)
	}

	// Non-nil replacement tags: replace user tags, ignore caller cloudemu: keys, keep existing cloudemu: keys.
	got, err = m.UpdateImageTags(ctx, img.ID, map[string]string{
		"env":                     "prod",
		"cloudemu:azureImageName": "evil",
	})
	if err != nil {
		t.Fatalf("UpdateImageTags(replace): %v", err)
	}
	if _, ok := got.Tags["keep"]; ok {
		t.Errorf("after replace update: old user tag 'keep' still present: %v", got.Tags)
	}
	if got.Tags["env"] != "prod" {
		t.Errorf("after replace update: env=%q, want %q", got.Tags["env"], "prod")
	}
	if got.Tags["cloudemu:azureImageName"] != "img-1" || got.Tags["cloudemu:azureRG"] != "rg-1" {
		t.Errorf("after replace update: internal tags modified: %v", got.Tags)
	}

	// Explicit empty map: clear user tags while keeping cloudemu: bookkeeping tags.
	got, err = m.UpdateImageTags(ctx, img.ID, map[string]string{})
	if err != nil {
		t.Fatalf("UpdateImageTags(empty): %v", err)
	}
	if _, ok := got.Tags["env"]; ok {
		t.Errorf("after empty update: user tag 'env' still present: %v", got.Tags)
	}
	if got.Tags["cloudemu:azureImageName"] != "img-1" || got.Tags["cloudemu:azureRG"] != "rg-1" {
		t.Errorf("after empty update: internal tags lost: %v", got.Tags)
	}
}
