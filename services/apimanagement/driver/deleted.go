package driver

import "time"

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
