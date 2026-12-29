package driver

import (
	"context"
	"time"
)

// GCPSystemRoutes serves the routes Google Cloud makes itself: the internet route
// of a network and a local route per range of a subnetwork. They come and go with
// the networks and subnetworks.
type GCPSystemRoutes interface {
	SystemRoutesGCP(ctx context.Context, project string) ([]GCPSystemRoute, error)
	// DeleteSystemRouteGCP deletes the internet route of a network. A local route
	// cannot be deleted.
	DeleteSystemRouteGCP(ctx context.Context, project, name string) error
}

// GCPSystemRoute is a route Google Cloud made.
type GCPSystemRoute struct {
	Name      string
	Network   string // name of the network
	DestRange string
	// Internet is true for the route to the internet, false for a local one.
	Internet  bool
	CreatedAt time.Time
}
