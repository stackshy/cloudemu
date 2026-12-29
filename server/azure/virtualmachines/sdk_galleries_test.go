package virtualmachines_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

type galleryClients struct {
	galleries *armcompute.GalleriesClient
	images    *armcompute.GalleryImagesClient
	versions  *armcompute.GalleryImageVersionsClient
	snapshots *armcompute.SnapshotsClient
	disks     *armcompute.DisksClient
}

func newGalleryClients(t *testing.T, ts *httptest.Server) galleryClients {
	t.Helper()

	opts := sdkClientOptions(ts)
	g, _ := armcompute.NewGalleriesClient(ppgSub, sdkconfig.AzureCredential(), opts)
	i, _ := armcompute.NewGalleryImagesClient(ppgSub, sdkconfig.AzureCredential(), opts)
	v, _ := armcompute.NewGalleryImageVersionsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	s, _ := armcompute.NewSnapshotsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	d, _ := armcompute.NewDisksClient(ppgSub, sdkconfig.AzureCredential(), opts)

	return galleryClients{galleries: g, images: i, versions: v, snapshots: s, disks: d}
}

func (c galleryClients) putGallery(ctx context.Context, name string) (armcompute.GalleriesClientCreateOrUpdateResponse, error) {
	p, err := c.galleries.BeginCreateOrUpdate(ctx, "rg-1", name, armcompute.Gallery{
		Location:   to.Ptr("eastus"),
		Tags:       map[string]*string{"env": to.Ptr("a")},
		Properties: &armcompute.GalleryProperties{Description: to.Ptr("demo")},
	}, nil)
	if err != nil {
		return armcompute.GalleriesClientCreateOrUpdateResponse{}, err
	}

	return p.PollUntilDone(ctx, pollFast())
}

func (c galleryClients) putImage(
	ctx context.Context, gallery, name, sku string,
) (armcompute.GalleryImagesClientCreateOrUpdateResponse, error) {
	p, err := c.images.BeginCreateOrUpdate(ctx, "rg-1", gallery, name, armcompute.GalleryImage{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.GalleryImageProperties{
			OSType:      to.Ptr(armcompute.OperatingSystemTypesLinux),
			OSState:     to.Ptr(armcompute.OperatingSystemStateTypesGeneralized),
			Identifier:  &armcompute.GalleryImageIdentifier{Publisher: to.Ptr("pub"), Offer: to.Ptr("offer"), SKU: to.Ptr(sku)},
			Description: to.Ptr("image"),
			Features:    []*armcompute.GalleryImageFeature{{Name: to.Ptr("SecurityType"), Value: to.Ptr("TrustedLaunch")}},
		},
	}, nil)
	if err != nil {
		return armcompute.GalleryImagesClientCreateOrUpdateResponse{}, err
	}

	return p.PollUntilDone(ctx, pollFast())
}

func (c galleryClients) putVersion(
	ctx context.Context, name, sourceID string,
) (armcompute.GalleryImageVersionsClientCreateOrUpdateResponse, error) {
	p, err := c.versions.BeginCreateOrUpdate(ctx, "rg-1", "gal_1", "img-1", name, armcompute.GalleryImageVersion{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.GalleryImageVersionProperties{
			StorageProfile: &armcompute.GalleryImageVersionStorageProfile{
				OSDiskImage: &armcompute.GalleryOSDiskImage{Source: &armcompute.GalleryDiskImageSource{ID: to.Ptr(sourceID)}},
			},
		},
	}, nil)
	if err != nil {
		return armcompute.GalleryImageVersionsClientCreateOrUpdateResponse{}, err
	}

	return p.PollUntilDone(ctx, pollFast())
}

// seedSnapshot creates a 16 GB disk and a snapshot of it in rg-1 and returns
// the snapshot id.
func (c galleryClients) seedSnapshot(ctx context.Context, t *testing.T) string {
	t.Helper()

	dp, err := c.disks.BeginCreateOrUpdate(ctx, "rg-1", "src-disk", armcompute.Disk{
		Location: to.Ptr("eastus"),
		SKU:      &armcompute.DiskSKU{Name: to.Ptr(armcompute.DiskStorageAccountTypesStandardLRS)},
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)},
			DiskSizeGB:   to.Ptr[int32](16),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	disk, err := dp.PollUntilDone(ctx, pollFast())
	if err != nil {
		t.Fatal(err)
	}

	sp, err := c.snapshots.BeginCreateOrUpdate(ctx, "rg-1", "src-snap", armcompute.Snapshot{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.SnapshotProperties{CreationData: &armcompute.CreationData{
			CreateOption: to.Ptr(armcompute.DiskCreateOptionCopy), SourceResourceID: disk.ID,
		}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	snap, err := sp.PollUntilDone(ctx, pollFast())
	if err != nil {
		t.Fatal(err)
	}

	return *snap.ID
}

func TestSDKGalleryLifecycle(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	c := newGalleryClients(t, ts)

	gal, err := c.putGallery(ctx, "gal_1")
	if err != nil {
		t.Fatalf("create gallery: %v", err)
	}

	if *gal.Properties.Identifier.UniqueName != "sub-1-GAL_1" || *gal.Properties.ProvisioningState != "Succeeded" ||
		gal.Properties.SharingProfile != nil {
		t.Fatalf("gallery = %+v", gal.Properties)
	}

	img, err := c.putImage(ctx, "gal_1", "img-1", "sku-1")
	if err != nil {
		t.Fatalf("create image: %v", err)
	}

	ip := img.Properties
	if *ip.HyperVGeneration != armcompute.HyperVGenerationV1 || *ip.Architecture != armcompute.ArchitectureX64 ||
		*ip.Description != "image" || len(ip.Features) != 1 || *ip.Features[0].Value != "TrustedLaunch" {
		t.Fatalf("image = %+v", ip)
	}

	snapID := c.seedSnapshot(ctx, t)

	ver, err := c.putVersion(ctx, "1.0.0", snapID)
	if err != nil {
		t.Fatalf("create version: %v", err)
	}

	vp := ver.Properties
	if *vp.StorageProfile.OSDiskImage.SizeInGB != 16 || *vp.StorageProfile.OSDiskImage.Source.ID != snapID ||
		*vp.PublishingProfile.ReplicaCount != 1 || *vp.PublishingProfile.TargetRegions[0].Name != "eastus" ||
		vp.PublishingProfile.PublishedDate == nil {
		t.Fatalf("version = %+v", vp)
	}

	assertGalleryUpdates(ctx, t, c)
	assertGalleryNesting(ctx, t, c)
}

// assertGalleryUpdates patches each level and reads replication status.
func assertGalleryUpdates(ctx context.Context, t *testing.T, c galleryClients) {
	t.Helper()

	gp, err := c.galleries.BeginUpdate(ctx, "rg-1", "gal_1", armcompute.GalleryUpdate{
		Tags: map[string]*string{"env": to.Ptr("b")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	gu, err := gp.PollUntilDone(ctx, pollFast())
	if err != nil || *gu.Tags["env"] != "b" || *gu.Properties.Description != "demo" {
		t.Fatalf("gallery update = %+v, %v", gu.Gallery, err)
	}

	vu, err := c.versions.BeginUpdate(ctx, "rg-1", "gal_1", "img-1", "1.0.0", armcompute.GalleryImageVersionUpdate{
		Properties: &armcompute.GalleryImageVersionProperties{
			PublishingProfile: &armcompute.GalleryImageVersionPublishingProfile{ExcludeFromLatest: to.Ptr(true)},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if v, err := vu.PollUntilDone(ctx, pollFast()); err != nil || !*v.Properties.PublishingProfile.ExcludeFromLatest {
		t.Fatalf("version update = %+v, %v", v.Properties, err)
	}

	got, err := c.versions.Get(ctx, "rg-1", "gal_1", "img-1", "1.0.0", &armcompute.GalleryImageVersionsClientGetOptions{
		Expand: to.Ptr(armcompute.ReplicationStatusTypesReplicationStatus),
	})
	if err != nil || *got.Properties.ReplicationStatus.AggregatedState != armcompute.AggregatedReplicationStateCompleted {
		t.Fatalf("replication status = %+v, %v", got.Properties, err)
	}
}

// assertGalleryNesting checks parents with children cannot be deleted and
// tears the tree down bottom-up.
func assertGalleryNesting(ctx context.Context, t *testing.T, c galleryClients) {
	t.Helper()

	_, err := c.galleries.BeginDelete(ctx, "rg-1", "gal_1", nil)
	wantARMError(t, err, http.StatusConflict, "CannotDeleteResource")

	_, err = c.images.BeginDelete(ctx, "rg-1", "gal_1", "img-1", nil)
	wantARMError(t, err, http.StatusConflict, "CannotDeleteResource")

	vd, err := c.versions.BeginDelete(ctx, "rg-1", "gal_1", "img-1", "1.0.0", nil)
	if err == nil {
		_, err = vd.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatal(err)
	}

	id, err := c.images.BeginDelete(ctx, "rg-1", "gal_1", "img-1", nil)
	if err == nil {
		_, err = id.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatal(err)
	}

	gd, err := c.galleries.BeginDelete(ctx, "rg-1", "gal_1", nil)
	if err == nil {
		_, err = gd.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatal(err)
	}

	_, err = c.galleries.Get(ctx, "rg-1", "gal_1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKGalleryErrors(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	c := newGalleryClients(t, ts)

	_, err := c.putGallery(ctx, "bad-name")
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = c.putImage(ctx, "missing", "img-1", "sku-1")
	wantARMError(t, err, http.StatusNotFound, "ParentResourceNotFound")

	if _, err := c.putGallery(ctx, "gal_1"); err != nil {
		t.Fatal(err)
	}

	if _, err := c.putImage(ctx, "gal_1", "img-1", "sku-1"); err != nil {
		t.Fatal(err)
	}

	_, err = c.putImage(ctx, "gal_1", "img-2", "sku-1")
	wantARMError(t, err, http.StatusConflict, "Conflict")

	p, err := c.images.BeginCreateOrUpdate(ctx, "rg-1", "gal_1", "img-1", armcompute.GalleryImage{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.GalleryImageProperties{
			OSType:     to.Ptr(armcompute.OperatingSystemTypesWindows),
			OSState:    to.Ptr(armcompute.OperatingSystemStateTypesGeneralized),
			Identifier: &armcompute.GalleryImageIdentifier{Publisher: to.Ptr("pub"), Offer: to.Ptr("offer"), SKU: to.Ptr("sku-1")},
		},
	}, nil)
	if err == nil {
		_, err = p.PollUntilDone(ctx, pollFast())
	}

	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	snapID := c.seedSnapshot(ctx, t)

	_, err = c.putVersion(ctx, "1.0", snapID)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = c.putVersion(ctx, "1.0.0", snapID+"-missing")
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")
}

// TestHostsReservationsGalleriesInventoryAndCascade checks the new resource
// types reach the inventory and die with their resource group.
func TestHostsReservationsGalleriesInventoryAndCascade(t *testing.T) {
	ts, p := newPlacementServer(t)
	ctx := context.Background()
	c := newGalleryClients(t, ts)
	opts := sdkClientOptions(ts)

	groups, _ := armcompute.NewDedicatedHostGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	hosts, _ := armcompute.NewDedicatedHostsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	crgs, _ := armcompute.NewCapacityReservationGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	if _, err := groups.CreateOrUpdate(ctx, "rg-1", "hg-1", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"), Properties: &armcompute.DedicatedHostGroupProperties{PlatformFaultDomainCount: to.Ptr[int32](1)},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := putHost(ctx, hosts, "hg-1", "h-1", "DSv3-Type1", 0); err != nil {
		t.Fatal(err)
	}

	if _, err := crgs.CreateOrUpdate(ctx, "rg-1", "crg-1", armcompute.CapacityReservationGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.putGallery(ctx, "gal_1"); err != nil {
		t.Fatal(err)
	}

	if _, err := c.putImage(ctx, "gal_1", "img-1", "sku-1"); err != nil {
		t.Fatal(err)
	}

	all, err := p.ResourceDiscovery.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]bool{}
	for i := range all {
		found[all[i].Type] = true
	}

	for _, typ := range []string{"DedicatedHostGroup", "DedicatedHost", "CapacityReservationGroup", "Gallery", "GalleryImage"} {
		if !found[typ] {
			t.Errorf("inventory has no %s row", typ)
		}
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete,
		ts.URL+"/subscriptions/sub-1/resourcegroups/rg-1?api-version=2021-04-01", http.NoBody)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	ensureRG(t, ts, ppgSub, "rg-1")

	_, err = hosts.Get(ctx, "rg-1", "hg-1", "h-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = c.images.Get(ctx, "rg-1", "gal_1", "img-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = crgs.Get(ctx, "rg-1", "crg-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

// TestSDKGalleryNamesAndSourceIDs checks image definition name rules and that
// a version's source id resolves case-insensitively within its subscription.
func TestSDKGalleryNamesAndSourceIDs(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	c := newGalleryClients(t, ts)

	if _, err := c.putGallery(ctx, "gal_1"); err != nil {
		t.Fatal(err)
	}

	_, err := c.putImage(ctx, "gal_1", "-bad", "sku-0")
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	if _, err = c.putImage(ctx, "gal_1", "img-1", "sku-1"); err != nil {
		t.Fatal(err)
	}

	snapID := c.seedSnapshot(ctx, t)

	otherSub := strings.Replace(snapID, "/subscriptions/"+ppgSub+"/", "/subscriptions/other-sub/", 1)
	_, err = c.putVersion(ctx, "1.0.0", otherSub)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	v, err := c.putVersion(ctx, "1.0.0", strings.ToUpper(snapID))
	if err != nil {
		t.Fatalf("upper-cased source id: %v", err)
	}

	if got := *v.Properties.StorageProfile.OSDiskImage.SizeInGB; got != 16 {
		t.Fatalf("sizeInGB = %d, want 16", got)
	}
}
