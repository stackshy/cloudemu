package scope

import "context"

// State is the lifecycle state of a container: an Azure resource group, a GCP
// project, an OCI compartment.
type State string

// The states of a container. The names are the ones GCP and OCI report.
const (
	StateActive   State = "ACTIVE"
	StateDeleting State = "DELETING"
	// StateMoving is a resource group that resources move out of or into.
	StateMoving          State = "MOVING"
	StateDeleteRequested State = "DELETE_REQUESTED"
	StateDeleted         State = "DELETED"
)

// Containers is what the owner of a kind of container answers about one.
type Containers interface {
	// State reports the state of the container s names, and false when it does
	// not exist.
	State(ctx context.Context, s Scope) (State, bool)
}

// Holder is a service that keeps resources in containers.
type Holder interface {
	// Holds returns the id of a resource the service has in s, or "".
	Holds(ctx context.Context, s Scope) (string, error)
}

// DeleteGuard can keep a container from being deleted, as a GCP lien does.
type DeleteGuard interface {
	// CheckDelete returns the error of a delete of s that must not happen.
	CheckDelete(ctx context.Context, s Scope) error
}

// Purger is a service whose resources go with their container.
type Purger interface {
	// Purge deletes what the service has in s.
	Purge(ctx context.Context, s Scope) error
}

// Member is a service that says what it has in a container and deletes it.
type Member interface {
	Holder
	Purger
}

// Mover is a Member whose resources can move to another resource group, which
// changes their ids and nothing else.
type Mover interface {
	// CheckMove reports why the resource of mv cannot move to its new group. It
	// is NotFound when the service has no such resource.
	CheckMove(ctx context.Context, mv Move) error
	// Move moves the resource. CheckMove has accepted it.
	Move(ctx context.Context, mv Move) error
}

// TreeMover is a service that keeps state on the resources of other services by
// their ARM id and follows a resource that moves.
type TreeMover interface {
	// MoveTree handles what the service keeps on the moved resource and on every
	// id under it.
	MoveTree(ctx context.Context, mv Move) error
}

// ExtensionMember is a service that keeps state on the resources of other
// services by their ARM id: tags at scope, event subscriptions, locks,
// diagnostic settings, unmodeled properties.
type ExtensionMember interface {
	TreeMover
	// PurgeTree deletes what the service keeps on armID and on every id under
	// it, compared case-insensitively.
	PurgeTree(ctx context.Context, armID string) error
}

// PurgePhaser is a Member that is purged before or after the others. A member
// without it is purged in PurgePhaseDefault.
type PurgePhaser interface{ PurgePhase() int }

// The purge phases, run in ascending order. A resource goes before the ones it
// refers to, or their delete is refused.
const (
	// PurgePhaseCompute comes first: deleting a VM detaches its NICs and disks.
	PurgePhaseCompute = 10
	PurgePhaseDefault = 50
	// PurgePhaseNetworkUsers is for load balancers, gateways, firewalls, bastion
	// hosts and Front Door, which refer to public IPs and subnets.
	PurgePhaseNetworkUsers = 80
	// PurgePhaseNetwork releases public IPs and deletes networks and private
	// DNS zones.
	PurgePhaseNetwork = 90
)

// Validator is a Member that can tell which of its resources are in a container
// that no longer exists.
type Validator interface {
	Orphans(ctx context.Context, live Containers) []string
}
