package compute

import (
	"slices"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestLocationCatalog(t *testing.T) {
	m := newTestMock()

	region, err := m.GetRegionGCP("p", "us-central1")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"us-central1-a", "us-central1-b", "us-central1-c", "us-central1-f", "us-central1-ai1a"}
	if region.Name != "us-central1" || !slices.Equal(region.Zones, want) {
		t.Errorf("us-central1 = %+v, want zones %v", region, want)
	}

	for _, r := range m.RegionsGCP() {
		if _, err := m.GetRegionGCP("p", r.Name); err != nil {
			t.Errorf("region %s: %v", r.Name, err)
		}

		for _, z := range r.Zones {
			assertNil(t, m.CheckZoneGCP("p", z))
		}
	}

	_, err = m.GetRegionGCP("p", "us-central1-a")
	assertRefused(t, err, cerrors.NotFound, "The resource 'projects/p/regions/us-central1-a' was not found")

	for _, zone := range []string{"", "a", "-a", "us-central1", "us-central1-z", "us-central1-ai1b", "nowhere1-a"} {
		assertRefused(t, m.CheckZoneGCP("p", zone), cerrors.NotFound, "The resource 'projects/p/zones/"+zone+"' was not found")
	}
}

func TestInstanceGroupManagerScope(t *testing.T) {
	m := newTestMock()

	assertNil(t, m.CheckInstanceGroupManagerScopeGCP("p", "zones", "us-central1-a"))
	assertNil(t, m.CheckInstanceGroupManagerScopeGCP("p", "regions", "us-central1"))

	assertRefused(t, m.CheckInstanceGroupManagerScopeGCP("p", "zones", "us-central1"), cerrors.NotFound,
		"The resource 'projects/p/zones/us-central1' was not found")
	assertRefused(t, m.CheckInstanceGroupManagerScopeGCP("p", "regions", "us-central1-a"), cerrors.NotFound,
		"The resource 'projects/p/regions/us-central1-a' was not found")
	assertRefused(t, m.CheckInstanceGroupManagerScopeGCP("p", "global", ""), cerrors.InvalidArgument,
		"instance group managers must be created in a zone or region")
}
