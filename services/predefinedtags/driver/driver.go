// Package driver defines the interface for the predefined tag names and values
// of an Azure subscription (Microsoft.Resources tagNames).
package driver

import "context"

// Name is a predefined tag name with its predefined values, in the casing first
// used.
type Name struct {
	Subscription string   `json:"subscription"`
	Name         string   `json:"name"`
	Values       []string `json:"values,omitempty"`
}

// PredefinedTags is the predefined tag API. Tag names match in any casing.
//
//cloudemu:primary
type PredefinedTags interface {
	// CreateOrUpdateTagName reports whether the name is new; an existing one is
	// returned unchanged.
	CreateOrUpdateTagName(ctx context.Context, subscription, name string) (tag *Name, created bool, err error)
	// CreateOrUpdateTagValue predefines the name too when needed and reports
	// whether the value is new.
	CreateOrUpdateTagValue(ctx context.Context, subscription, name, value string) (tag *Name, created bool, err error)
	// DeleteTagName reports whether the name existed. inUse says that a resource
	// or resource group carries the name, which refuses the delete.
	DeleteTagName(ctx context.Context, subscription, name string, inUse bool) (bool, error)
	// DeleteTagValue reports whether the value existed. inUse says that a
	// resource carries the name with this value, which refuses the delete.
	DeleteTagValue(ctx context.Context, subscription, name, value string, inUse bool) (bool, error)
	// ListTagNames lists a subscription's predefined names, ordered by name.
	ListTagNames(ctx context.Context, subscription string) ([]Name, error)
}
