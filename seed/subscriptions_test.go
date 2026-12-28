package seed_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/seed"
)

func TestSeedAzureSubscriptions(t *testing.T) {
	f, err := seed.Load([]byte(`{"azureSubscriptions":["sub-seeded","sub-second"]}`))
	if err != nil {
		t.Fatal(err)
	}

	if f.ResourceCount() != 2 {
		t.Errorf("ResourceCount = %d, want 2", f.ResourceCount())
	}

	cloud := cloudemu.NewAzure()
	target := seed.Target{Subscriptions: cloud.Subscriptions.Mock}

	if err := seed.Apply(t.Context(), f, target); err != nil {
		t.Fatal(err)
	}

	for _, id := range f.AzureSubscriptions {
		if _, err := cloud.Subscriptions.GetSubscription(t.Context(), id); err != nil {
			t.Errorf("GetSubscription(%s): %v", id, err)
		}
	}

	if err := seed.Apply(t.Context(), f, target); err == nil {
		t.Error("seeding an existing subscription succeeded")
	}

	if err := seed.Apply(t.Context(), f, target, seed.IgnoreExisting()); err != nil {
		t.Errorf("with IgnoreExisting: %v", err)
	}

	if err := seed.Apply(t.Context(), f, seed.Target{}); err == nil {
		t.Error("a target without a subscription store accepted the fixture")
	}

	if err := seed.Apply(t.Context(), seed.Fixtures{AzureSubscriptions: []string{""}}, target); err == nil {
		t.Error("an empty id was accepted")
	}
}
