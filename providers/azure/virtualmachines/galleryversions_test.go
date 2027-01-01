package virtualmachines

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestGalleryImageVersionSource checks the source of a new image version: it
// has to exist, and the version takes over the size of its disk.
func TestGalleryImageVersionSource(t *testing.T) {
	const compute = "/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.Compute/"

	m := newTestMock()
	seedHostsReservationsGalleries(t.Context(), t, m)

	tags := func(nameTag, name string) map[string]string {
		return map[string]string{nameTag: name, rgTag: "rg1", subTag: "s1"}
	}

	m.volumes.Set("d", &driver.VolumeInfo{ID: "d", Size: 77, Tags: tags(diskNameTag, "d")})
	m.images.Set("i", &driver.ImageInfo{ID: "i", Tags: tags(imageNameTag, "i")})

	if _, err := m.RunInstances(t.Context(), driver.InstanceConfig{
		ImageID: "img", InstanceType: "Standard_B1s", ResourceGroup: "rg1", Tags: tags(armNameTag, "vm"),
	}, 1); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		source string
		size   int // 0: refused
	}{
		{"nope", 0},
		{compute + "disks/ghost", 0},
		{compute + "snapshots/ghost", 0},
		{compute + "images/ghost", 0},
		{compute + "virtualMachines/ghost", 0},
		{compute + "availabilitySets/d", 0},
		{compute + "galleries/gal/images/img", 0},
		{compute + "galleries/gal/images/img/versions/9.0.0", 0},
		{"/subscriptions/s2/resourceGroups/rg1/providers/Microsoft.Compute/disks/d", 0},
		{"/subscriptions/s1/resourceGroups/rg1/providers/Microsoft.Network/disks/d", 0},
		{"/SUBSCRIPTIONS/s1/resourcegroups/RG1/Providers/microsoft.compute/DISKS/D", 77},
		{testSnapshotID, 40},
		{compute + "images/i", imageDiskSizeGB},
		{compute + "virtualMachines/vm", imageDiskSizeGB},
		{compute + "galleries/gal/images/img/versions/1.0.0", 40},
	} {
		v, err := m.PutGalleryImageVersion(t.Context(), driver.AzureGalleryImageVersion{
			Location: "eastus", Name: "2.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: "img", SourceID: tt.source,
		})
		if tt.size == 0 {
			wantCode(t, err, cerrors.InvalidArgument)
			continue
		}

		if err != nil || v.OSDiskSizeGB != tt.size || v.OSDiskHostCaching != hostCachingDefault {
			t.Errorf("%s: version %+v (%v), want %d GB", tt.source, v, err, tt.size)
		}

		wantCode(t, m.DeleteGalleryImageVersion(t.Context(), "s1", "rg1", "gal", "img", "2.0.0"), cerrors.OK)
	}
}

// TestReplaceGalleryImageVersionWithoutItsSource replaces a version after its
// source was deleted: Azure copies the data, so the source is not needed.
func TestReplaceGalleryImageVersionWithoutItsSource(t *testing.T) {
	m := newTestMock()
	seedHostsReservationsGalleries(t.Context(), t, m)
	m.snapshots.Delete("snap")

	v, err := m.PutGalleryImageVersion(t.Context(), driver.AzureGalleryImageVersion{
		Location: "eastus", Name: "1.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: "img",
		OSDiskSourceID: testSnapshotID,
	})
	if err != nil || v.OSDiskSizeGB != 40 {
		t.Errorf("version %+v (%v), want it with 40 GB", v, err)
	}
}
