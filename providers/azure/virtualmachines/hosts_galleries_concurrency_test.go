package virtualmachines

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const contendedRounds = 200

// treeFamily drives one parent/child family by round name.
type treeFamily struct {
	name        string
	putParent   func(ctx context.Context, m *Mock, parent string) error
	putChild    func(ctx context.Context, m *Mock, parent string) error
	delParent   func(ctx context.Context, m *Mock, parent string) error
	parentFound func(ctx context.Context, m *Mock, parent string) bool
	childFound  func(ctx context.Context, m *Mock, parent string) bool
}

func treeFamilies() []treeFamily {
	return []treeFamily{
		{
			name: "host group/host",
			putParent: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutDedicatedHostGroup(ctx, driver.AzureDedicatedHostGroup{
					Name: p, Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", PlatformFaultDomainCount: 1,
				})
				return err
			},
			putChild: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutDedicatedHost(ctx, driver.AzureDedicatedHost{
					Location: "eastus",
					Name:     "h", Subscription: "s1", ResourceGroup: "rg1", HostGroup: p, SKUName: "DSv3-Type1",
				})
				return err
			},
			delParent: func(ctx context.Context, m *Mock, p string) error {
				return m.DeleteDedicatedHostGroup(ctx, "s1", "rg1", p)
			},
			parentFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetDedicatedHostGroup(ctx, "s1", "rg1", p)
				return err == nil
			},
			childFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetDedicatedHost(ctx, "s1", "rg1", p, "h")
				return err == nil
			},
		},
		{
			name: "reservation group/reservation",
			putParent: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutCapacityReservationGroup(ctx, driver.AzureCapacityReservationGroup{
					Name: p, Subscription: "s1", ResourceGroup: "rg1", Location: "eastus",
				})
				return err
			},
			putChild: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutCapacityReservation(ctx, driver.AzureCapacityReservation{
					Location: "eastus",
					Name:     "r", Subscription: "s1", ResourceGroup: "rg1", Group: p, SKUName: "Standard_D2s_v3", Capacity: 1,
				})
				return err
			},
			delParent: func(ctx context.Context, m *Mock, p string) error {
				return m.DeleteCapacityReservationGroup(ctx, "s1", "rg1", p)
			},
			parentFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetCapacityReservationGroup(ctx, "s1", "rg1", p)
				return err == nil
			},
			childFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetCapacityReservation(ctx, "s1", "rg1", p, "r")
				return err == nil
			},
		},
		{
			name: "gallery/image",
			putParent: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutGallery(ctx, driver.AzureGallery{Name: p, Subscription: "s1", ResourceGroup: "rg1", Location: "eastus"})
				return err
			},
			putChild: func(ctx context.Context, m *Mock, p string) error {
				_, err := m.PutGalleryImage(ctx, testImage(p, "img", "sku"))
				return err
			},
			delParent: func(ctx context.Context, m *Mock, p string) error {
				return m.DeleteGallery(ctx, "s1", "rg1", p)
			},
			parentFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetGallery(ctx, "s1", "rg1", p)
				return err == nil
			},
			childFound: func(ctx context.Context, m *Mock, p string) bool {
				_, err := m.GetGalleryImage(ctx, "s1", "rg1", p, "img")
				return err == nil
			},
		},
	}
}

func testImage(gallery, name, sku string) driver.AzureGalleryImage {
	return driver.AzureGalleryImage{
		Location: "eastus",
		Name:     name, Subscription: "s1", ResourceGroup: "rg1", Gallery: gallery, OSType: "Linux", OSState: "Generalized",
		Publisher: "p", Offer: "o", SKU: sku,
	}
}

// TestParentDeleteChildCreateRace races a child create against its parent's
// delete: the parent must never be gone while the child exists.
func TestParentDeleteChildCreateRace(t *testing.T) {
	for _, f := range treeFamilies() {
		t.Run(f.name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestMock()

			for i := range contendedRounds {
				parent := fmt.Sprintf("p%d", i)
				if err := f.putParent(ctx, m, parent); err != nil {
					t.Fatal(err)
				}

				var wg sync.WaitGroup

				wg.Add(2)

				go func() { defer wg.Done(); _ = f.putChild(ctx, m, parent) }()
				go func() { defer wg.Done(); _ = f.delParent(ctx, m, parent) }()

				wg.Wait()

				if !f.parentFound(ctx, m, parent) && f.childFound(ctx, m, parent) {
					t.Fatalf("round %d: child left behind after its parent was deleted", i)
				}
			}
		})
	}
}

// TestGalleryImageDeleteVersionCreateRace races a version create against its
// image definition's delete.
func TestGalleryImageDeleteVersionCreateRace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	seedSnapshot(m)

	if _, err := m.PutGallery(ctx, driver.AzureGallery{Name: "gal", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
		t.Fatal(err)
	}

	for i := range contendedRounds {
		img := fmt.Sprintf("img%d", i)
		if _, err := m.PutGalleryImage(ctx, testImage("gal", img, img)); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			_, _ = m.PutGalleryImageVersion(ctx, driver.AzureGalleryImageVersion{
				Location: "eastus",
				Name:     "1.0.0", Subscription: "s1", ResourceGroup: "rg1", Gallery: "gal", Image: img, OSDiskSourceID: testSnapshotID,
			})
		}()
		go func() { defer wg.Done(); _ = m.DeleteGalleryImage(ctx, "s1", "rg1", "gal", img) }()

		wg.Wait()

		_, imgErr := m.GetGalleryImage(ctx, "s1", "rg1", "gal", img)
		_, verErr := m.GetGalleryImageVersion(ctx, "s1", "rg1", "gal", img, "1.0.0")

		if imgErr != nil && verErr == nil {
			t.Fatalf("round %d: version left behind after its image definition was deleted", i)
		}
	}
}

// TestGalleryImageIdentifierRace sends concurrent creates that share one
// identifier: exactly one may succeed.
func TestGalleryImageIdentifierRace(t *testing.T) {
	const writers = 4

	ctx := context.Background()
	m := newTestMock()

	for i := range contendedRounds {
		gal := fmt.Sprintf("gal%d", i)
		if _, err := m.PutGallery(ctx, driver.AzureGallery{Name: gal, Subscription: "s1", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup

		for w := range writers {
			wg.Add(1)

			go func() {
				defer wg.Done()

				_, _ = m.PutGalleryImage(ctx, testImage(gal, fmt.Sprintf("img%d", w), "same"))
			}()
		}

		wg.Wait()

		if got := len(m.galleryImagesOf("s1", "rg1", gal)); got != 1 {
			t.Fatalf("round %d: %d image definitions share one identifier, want 1", i, got)
		}
	}
}

func TestDedicatedHostProvisioningTimeSetOnce(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))

	if _, err := m.PutDedicatedHostGroup(ctx, driver.AzureDedicatedHostGroup{
		Name: "hg", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", PlatformFaultDomainCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	host := driver.AzureDedicatedHost{
		Name: "h", Subscription: "s1", ResourceGroup: "rg1", HostGroup: "hg", Location: "eastus", SKUName: "DSv3-Type1",
	}

	first, err := m.PutDedicatedHost(ctx, host)
	if err != nil {
		t.Fatal(err)
	}

	clk.Advance(time.Hour)

	host.Tags = map[string]string{"k": "v"}

	second, err := m.PutDedicatedHost(ctx, host)
	if err != nil {
		t.Fatal(err)
	}

	if second.ProvisioningTime != first.ProvisioningTime {
		t.Fatalf("provisioningTime moved from %s to %s on update", first.ProvisioningTime, second.ProvisioningTime)
	}
}

func TestZonesAndImageNameRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.PutDedicatedHostGroup(ctx, driver.AzureDedicatedHostGroup{
		Name: "hg", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", PlatformFaultDomainCount: 1,
		Zones: []string{"1", "2"},
	})
	wantCode(t, err, cerrors.InvalidArgument)

	crg := driver.AzureCapacityReservationGroup{
		Name: "crg", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus", Zones: []string{"1", "2"},
	}
	if _, err = m.PutCapacityReservationGroup(ctx, crg); err != nil {
		t.Fatal(err)
	}

	crg.Zones = []string{"2", "1"}
	if _, err = m.PutCapacityReservationGroup(ctx, crg); err != nil {
		t.Fatalf("same zones in another order rejected: %v", err)
	}

	crg.Zones = []string{"1", "3"}
	_, err = m.PutCapacityReservationGroup(ctx, crg)
	wantCode(t, err, cerrors.InvalidArgument)

	if _, err = m.PutGallery(ctx, driver.AzureGallery{Name: "gal", Subscription: "s1", ResourceGroup: "rg1", Location: "eastus"}); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"-bad", "bad-", "bad name", "a/b", strings.Repeat("a", 81)} {
		_, err = m.PutGalleryImage(ctx, testImage("gal", bad, bad))
		wantCode(t, err, cerrors.InvalidArgument)
	}

	if _, err = m.PutGalleryImage(ctx, testImage("gal", "ok-name_1.x", "s")); err != nil {
		t.Fatalf("valid image name rejected: %v", err)
	}
}
