package virtualmachines

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func wantCode(t *testing.T, err error, code cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != code {
		t.Fatalf("err = %v, want code %v", err, code)
	}
}

const testSnapshotID = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.Compute/snapshots/snap"

// seedSnapshot stores the snapshot that the image versions of the tests copy.
func seedSnapshot(m *Mock) {
	m.snapshots.Set("snap", &driver.SnapshotInfo{
		ID: "snap", Size: 40, Tags: map[string]string{snapshotNameTag: "snap", rgTag: "rg1", subTag: "s1"},
	})
}

func seedHostsReservationsGalleries(ctx context.Context, t *testing.T, m *Mock) {
	t.Helper()
	seedSnapshot(m)

	steps := []func() error{
		func() error {
			_, err := m.PutDedicatedHostGroup(ctx, driver.AzureDedicatedHostGroup{
				Name: "hg", Subscription: "s1", ResourceGroup: "rg1", Location: "East US", PlatformFaultDomainCount: 2,
			})
			return err
		},
		func() error {
			_, err := m.PutDedicatedHost(ctx, driver.AzureDedicatedHost{
				Name: "h1", Subscription: "s1", ResourceGroup: "rg1", HostGroup: "hg", Location: "eastus",
				SKUName: "DSv3-Type1", PlatformFaultDomain: 1,
			})
			return err
		},
		func() error {
			_, err := m.PutCapacityReservationGroup(ctx, driver.AzureCapacityReservationGroup{
				Name: "crg", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", Zones: []string{"1"},
			})
			return err
		},
		func() error {
			_, err := m.PutCapacityReservation(ctx, driver.AzureCapacityReservation{
				Location: "eastus",
				Name:     "cr", Subscription: "s1", ResourceGroup: "rg1", Group: "crg", SKUName: "Standard_D2s_v3",
				Capacity: 1, Zones: []string{"1"},
			})
			return err
		},
		func() error {
			_, err := m.PutGallery(ctx, driver.AzureGallery{Name: "gal", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus"})
			return err
		},
		func() error {
			_, err := m.PutGalleryImage(ctx, driver.AzureGalleryImage{
				Location: "eastus",
				Name:     "img", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", OSType: "linux", OSState: "Generalized",
				Publisher: "p", Offer: "o", SKU: "s", Properties: map[string]any{"description": "d"},
			})
			return err
		},
		func() error {
			_, err := m.PutGalleryImageVersion(ctx, driver.AzureGalleryImageVersion{
				Location: "eastus",
				Name:     "1.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: "img",
				OSDiskSourceID: testSnapshotID,
			})
			return err
		},
	}

	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostsReservationsGalleriesDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedHostsReservationsGalleries(ctx, t, m)

	h, _ := m.GetDedicatedHost(ctx, "s1", "RG1", "hg", "h1")
	if h.HostID == "" || h.LicenseType != "None" || !*h.AutoReplaceOnFailure || h.Location != "East US" {
		t.Errorf("host defaults = %+v", h)
	}

	r, _ := m.GetCapacityReservation(ctx, "s1", "rg1", "crg", "cr")
	if r.ReservationID == "" || r.TimeCreated == "" || r.Location != "eastus" {
		t.Errorf("reservation defaults = %+v", r)
	}

	img, _ := m.GetGalleryImage(ctx, "s1", "rg1", "gal", "img")
	if img.OSType != "Linux" || img.HyperVGeneration != "V1" || img.Architecture != "x64" {
		t.Errorf("image defaults = %+v", img)
	}

	v, _ := m.GetGalleryImageVersion(ctx, "s1", "rg1", "gal", "img", "1.0.0")
	if v.ReplicaCount != 1 || v.StorageAccountType != "Standard_LRS" || v.ReplicationMode != "Full" ||
		len(v.TargetRegions) != 1 || v.TargetRegions[0].Name != "eastus" || v.PublishedDate == "" {
		t.Errorf("version defaults = %+v", v)
	}
}

func TestHostsReservationsGalleriesParentRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedHostsReservationsGalleries(ctx, t, m)

	wantCode(t, m.DeleteDedicatedHostGroup(ctx, "s1", "rg1", "hg"), cerrors.FailedPrecondition)
	wantCode(t, m.DeleteCapacityReservationGroup(ctx, "s1", "rg1", "crg"), cerrors.FailedPrecondition)
	wantCode(t, m.DeleteGallery(ctx, "s1", "rg1", "gal"), cerrors.FailedPrecondition)
	wantCode(t, m.DeleteGalleryImage(ctx, "s1", "rg1", "gal", "img"), cerrors.FailedPrecondition)

	_, err := m.PutDedicatedHost(ctx, driver.AzureDedicatedHost{
		Name: "h2", Subscription: "s1", ResourceGroup: "rg1", HostGroup: "hg", Location: "westus", SKUName: "DSv3-Type1",
	})
	wantCode(t, err, cerrors.InvalidArgument)

	_, err = m.PutGalleryImage(ctx, driver.AzureGalleryImage{
		Location: "eastus",
		Name:     "img2", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", OSType: "Linux", OSState: "Generalized",
		Publisher: "P", Offer: "O", SKU: "S",
	})
	wantCode(t, err, cerrors.AlreadyExists)

	_, err = m.PutGalleryImageVersion(ctx, driver.AzureGalleryImageVersion{
		Location: "eastus",
		Name:     "1.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: "img", SourceID: "/other",
	})
	wantCode(t, err, cerrors.InvalidArgument)

	wantCode(t, m.DeleteGalleryImageVersion(ctx, "s1", "rg1", "gal", "img", "1.0.0"), cerrors.OK)
	wantCode(t, m.DeleteGalleryImage(ctx, "s1", "rg1", "gal", "img"), cerrors.OK)
	wantCode(t, m.DeleteGallery(ctx, "s1", "rg1", "gal"), cerrors.OK)
	wantCode(t, m.DeleteGallery(ctx, "s1", "rg1", "gal"), cerrors.NotFound)
}

func TestHostsReservationsGalleriesSnapshotAndPurge(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	seedHostsReservationsGalleries(ctx, t, src)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err = dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	before, _ := src.GetDedicatedHost(ctx, "s1", "rg1", "hg", "h1")
	after, err := dst.GetDedicatedHost(ctx, "s1", "rg1", "hg", "h1")

	if err != nil || after.HostID != before.HostID {
		t.Fatalf("restored host = %+v, %v", after, err)
	}

	if v, err := dst.GetGalleryImageVersion(ctx, "s1", "rg1", "gal", "img", "1.0.0"); err != nil || v.PublishedDate == "" {
		t.Fatalf("restored version = %+v, %v", v, err)
	}

	if err := dst.Purge(ctx, scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}); err != nil {
		t.Fatal(err)
	}

	groups, _ := dst.AllDedicatedHostGroups(ctx)
	hosts, _ := dst.AllDedicatedHosts(ctx)
	res, _ := dst.AllCapacityReservations(ctx)
	gals, _ := dst.AllGalleries(ctx)
	vers, _ := dst.AllGalleryImageVersions(ctx)

	if len(groups)+len(hosts)+len(res)+len(gals)+len(vers) != 0 {
		t.Errorf("purge left %d groups, %d hosts, %d reservations, %d galleries, %d versions",
			len(groups), len(hosts), len(res), len(gals), len(vers))
	}
}

func TestGalleryImageVersionReplaceKeepsSource(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedHostsReservationsGalleries(ctx, t, m)

	v, err := m.PutGalleryImageVersion(ctx, driver.AzureGalleryImageVersion{
		Location: "eastus",
		Name:     "1.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: "img", ExcludeFromLatest: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if v.OSDiskSourceID == "" || !v.ExcludeFromLatest {
		t.Errorf("replace without source = %+v", v)
	}
}
