package awsregions

import (
	"sort"
	"testing"
)

func TestKnown(t *testing.T) {
	for _, r := range []string{"us-east-1", "eu-central-2", "ap-southeast-7", "us-gov-west-1", "cn-north-1", "eusc-de-east-1", "us-isof-south-1", "us-isof-east-1"} {
		if !Known(r) {
			t.Errorf("Known(%q) = false, want true", r)
		}
	}

	for _, r := range []string{"", "xx-fake-1", "us-east", "not-a-region", "US-EAST-1"} {
		if Known(r) {
			t.Errorf("Known(%q) = true, want false", r)
		}
	}
}

func TestCatalogSortedUniqueAndPinned(t *testing.T) {
	all := regions

	if !sort.StringsAreSorted(all) {
		t.Error("region list must stay sorted")
	}

	for i := 1; i < len(all); i++ {
		if all[i] == all[i-1] {
			t.Errorf("duplicate region %q", all[i])
		}
	}

	// Bump AsOf (and this pin) together with any change to the list.
	if AsOf != "2026-12-13" || len(all) != 44 {
		t.Errorf("catalog changed: AsOf=%s len=%d; update the pin deliberately", AsOf, len(all))
	}
}

func TestCommercial(t *testing.T) {
	got := Commercial()

	seen := map[string]bool{}
	for _, r := range got {
		seen[r] = true
	}

	for _, want := range []string{"us-east-1", "eu-west-1", "af-south-1", "mx-central-1"} {
		if !seen[want] {
			t.Errorf("Commercial() lacks %s", want)
		}
	}

	for _, not := range []string{"cn-north-1", "us-gov-west-1", "us-iso-east-1", "us-isob-east-1", "us-isof-south-1", "eusc-de-east-1"} {
		if seen[not] {
			t.Errorf("Commercial() includes %s", not)
		}
	}

	got[0] = "changed"
	if Commercial()[0] == "changed" {
		t.Error("Commercial() returned the catalog itself, not a copy")
	}
}
