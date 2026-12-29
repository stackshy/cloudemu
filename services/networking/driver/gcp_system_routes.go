package driver

import (
	"cmp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The directions of networks.listPeeringRoutes.
const (
	GCPPeeringIncoming = "INCOMING"
	GCPPeeringOutgoing = "OUTGOING"
)

// GCPPeeringDirection checks the direction of a peering route list and returns
// it, by default INCOMING.
func GCPPeeringDirection(direction string) (string, error) {
	direction = cmp.Or(direction, GCPPeeringIncoming)
	if direction != GCPPeeringIncoming && direction != GCPPeeringOutgoing {
		return "", cerrors.New(cerrors.InvalidArgument,
			"Invalid value for field 'direction': '"+direction+"'. Must be INCOMING or OUTGOING.")
	}

	return direction, nil
}

// CheckGCPSystemRouteDelete refuses to delete a route of a subnetwork. The
// default internet route can go, which Terraform's
// delete_default_routes_on_create does.
func CheckGCPSystemRouteDelete(name string, internet bool) error {
	if internet {
		return nil
	}

	return cerrors.New(cerrors.InvalidArgument,
		"Invalid value for field 'route': '"+name+"'. The local route cannot be deleted.")
}
