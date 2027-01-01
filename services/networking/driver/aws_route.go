package driver

import "context"

// RouteReplacer is an OPTIONAL capability, discovered by type assertion: AWS EC2
// changes the target of an existing route.
type RouteReplacer interface {
	ReplaceRoute(ctx context.Context, routeTableID, destinationCIDR, targetID, targetType string) error
}
