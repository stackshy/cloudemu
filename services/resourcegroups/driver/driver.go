// Package driver defines the interface for Azure resource groups
// (Microsoft.Resources/resourceGroups).
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ResourceGroups is the resource group API. A group is its ARM JSON body, named
// by subscription and name in any casing; the body keeps the original casing.
//
//cloudemu:primary
type ResourceGroups interface {
	// CreateOrUpdateResourceGroup stores body as the group and reports whether it
	// replaced one.
	CreateOrUpdateResourceGroup(ctx context.Context, subscription, name string, body map[string]any) (existed bool, err error)
	// UpdateResourceGroup sets the top-level members of an existing group that
	// changes holds and returns the result.
	UpdateResourceGroup(ctx context.Context, subscription, name string, changes map[string]any) (map[string]any, error)
	GetResourceGroup(ctx context.Context, subscription, name string) (map[string]any, error)
	// CheckResourceGroupExistence reports whether the group exists.
	CheckResourceGroupExistence(ctx context.Context, subscription, name string) (bool, error)
	// DeleteResourceGroup deletes the group with everything in it and reports
	// whether the delete started. When a resource cannot be deleted the group stays
	// and the operation of the delete says why.
	DeleteResourceGroup(ctx context.Context, subscription, name string) (existed bool, err error)
	// Move moves the resources with the ARM ids resources out of the group into the
	// group with the ARM id target. validateOnly checks the request and moves
	// nothing.
	Move(ctx context.Context, subscription, name, target string, resources []string, validateOnly bool) error
	// ListResourceGroups lists a subscription's groups, ordered by name.
	ListResourceGroups(ctx context.Context, subscription string) ([]map[string]any, error)
}

// Membership is what the server reads on requests that are no resource group
// operation: every resource request checks its group. It takes no context: a
// fault on the group operations must not reach those requests.
type Membership interface {
	// State reports the state of the group s names, and false when it does not
	// exist.
	scope.Containers
	// Get returns a copy of the group's body.
	Get(subscription, name string) (map[string]any, bool)
	Exists(subscription, name string) bool
	// Put stores body as the group and reports whether it replaced one.
	Put(subscription, name string, body map[string]any) (existed bool)
	// List returns copies of a subscription's groups, ordered by name.
	List(subscription string) []map[string]any
}

// GroupRequirer refuses a request on a resource group that does not exist. Like
// Membership it takes no context, so a fault on the group operations does not
// reach those requests.
type GroupRequirer interface {
	RequireResourceGroup(subscription, name string) error
}
