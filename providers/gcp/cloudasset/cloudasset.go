// Package cloudasset is the in-memory backend for Cloud Asset Inventory feeds
// and exports. An export reads the other services through the inventory the
// factory wires.
package cloudasset

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

var _ driver.CloudAsset = (*Mock)(nil)

// Inventory lists the resources of the provider. *resourcediscovery.Engine
// implements it.
type Inventory interface {
	List(ctx context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error)
}

// Mock holds the asset feeds, keyed by full name.
type Mock struct {
	feeds     *memstore.Store[driver.Feed]
	inventory Inventory
	projectID func(number string) (string, bool)
	opts      *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty Cloud Asset backend. Without SetInventory an export
// finds no asset.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		feeds:     memstore.New[driver.Feed](counted),
		projectID: func(string) (string, bool) { return "", false },
		opts:      opts,
	}
}

// SetInventory sets what ExportAssets reads. The factory calls it once, before
// the provider is used.
func (m *Mock) SetInventory(inv Inventory) { m.inventory = inv }

// SetProjectNumberResolver lets a feed be named by its project's number as
// well as by its ID: gcloud creates a feed with the ID and reads it with the
// number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }
