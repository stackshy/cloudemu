package seed_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/seed"
)

// TestSeedOCMOfflineTokens: a seeded token is one the OCM provider takes, twice
// is fine, and a target without OCM or an unusable token is refused.
func TestSeedOCMOfflineTokens(t *testing.T) {
	f, err := seed.Load([]byte(`{"ocmOfflineTokens":["offline-1"]}`))
	if err != nil {
		t.Fatal(err)
	}

	if f.ResourceCount() != 1 {
		t.Errorf("ResourceCount = %d, want 1", f.ResourceCount())
	}

	cloud := cloudemu.NewAWS()
	target := seed.Target{OCM: cloud.OCM.Mock}

	for range 2 {
		if err := seed.Apply(t.Context(), f, target); err != nil {
			t.Fatal(err)
		}
	}

	if !cloud.OCM.VerifyOfflineToken("offline-1") {
		t.Error("the seeded token is not valid")
	}

	if err := seed.Apply(t.Context(), f, seed.Target{}); err == nil {
		t.Error("a target without OCM accepted the fixture")
	}

	for _, bad := range []string{"", "a b"} {
		if err := seed.Apply(t.Context(), seed.Fixtures{OCMOfflineTokens: []string{bad}}, target); err == nil {
			t.Errorf("token %q was accepted", bad)
		}
	}
}
