// Package driver defines the interface for Azure resource groups
// (Microsoft.Resources/resourceGroups).
package driver

import (
	"context"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Deletion is the outcome of a resource group delete that started. Failure
// is set when a resource in the group could not be deleted.
type Deletion struct {
	Failure *opdriver.Error
}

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
	// DeleteResourceGroup deletes the group record, not the resources in it, and
	// reports whether the group existed.
	DeleteResourceGroup(ctx context.Context, subscription, name string) (bool, error)
	// BeginDeleteResourceGroup is a client's delete: it deletes the group and
	// runs purge to delete what is in it. When purge fails the group stays and
	// the result says why.
	BeginDeleteResourceGroup(ctx context.Context, subscription, name string, purge func(context.Context) error) (*Deletion, error)
	// RecordMove starts the operation of a finished move of the group's
	// resources, or of the check of one.
	RecordMove(ctx context.Context, subscription, name string) error
	// ListResourceGroups lists a subscription's groups, ordered by name.
	ListResourceGroups(ctx context.Context, subscription string) ([]map[string]any, error)
}

// Membership is what the server reads on requests that are no resource group
// operation: every resource request checks its group. It takes no context: a
// fault on the group operations must not reach those requests.
type Membership interface {
	// Get returns a copy of the group's body.
	Get(subscription, name string) (map[string]any, bool)
	Exists(subscription, name string) bool
	// Put stores body as the group and reports whether it replaced one.
	Put(subscription, name string, body map[string]any) (existed bool)
	// List returns copies of a subscription's groups, ordered by name.
	List(subscription string) []map[string]any
}
