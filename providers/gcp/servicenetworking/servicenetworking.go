// Package servicenetworking is the in-memory backend for GCP Service
// Networking private services access connections. A connection is a record
// per service and consumer network; the peering it stands for is not modeled, because
// nothing in the emulator routes packets.
package servicenetworking

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

var _ driver.ServiceNetworking = (*Mock)(nil)

// Mock holds the connections, keyed by consumer network and service.
type Mock struct {
	connections *memstore.Store[driver.Connection]
	opts        *config.Options
	projectID   func(number string) (string, bool) // see SetProjectNumberResolver

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty Service Networking backend.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, connections: memstore.New[driver.Connection](counted), opts: opts}
}
