package driver

import (
	"context"
	"time"
)

// DeletedServices manages the soft-deleted services.
type DeletedServices interface {
	// GetDeletedService returns the soft-deleted service name in sub/location, or a
	// NotFound error when nothing by that name is soft-deleted there.
	GetDeletedService(ctx context.Context, sub, location, name string) (DeletedService, error)
	// ListDeletedServices returns every soft-deleted service in the subscription,
	// sorted by name.
	ListDeletedServices(ctx context.Context, sub string) ([]DeletedService, error)
	// PurgeDeletedService permanently removes a soft-deleted service, freeing its
	// name. It is a NotFound error when nothing by that name is soft-deleted there.
	PurgeDeletedService(ctx context.Context, sub, location, name string) (DeletedService, error)
}

// DeletedService is a soft-deleted service: the service as it was when deleted
// (with its child resources), when it was deleted and when it will be purged.
type DeletedService struct {
	Service            Service   `json:"service"`
	Children           *Children `json:"children,omitempty"`
	DeletionDate       time.Time `json:"deletionDate"`
	ScheduledPurgeDate time.Time `json:"scheduledPurgeDate"`
}

// ARMID is the deleted service's own resource id,
// /subscriptions/{s}/providers/Microsoft.ApiManagement/locations/{l}/deletedservices/{name}.
func (d *DeletedService) ARMID() string {
	return "/subscriptions/" + d.Service.Subscription + "/providers/" + ProviderNamespace +
		"/locations/" + NormalizeLocation(d.Service.Location) + "/deletedservices/" + d.Service.Name
}
