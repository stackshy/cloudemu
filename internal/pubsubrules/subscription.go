package pubsubrules

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const deliveryConflictMsg = "Only one of push_config, bigquery_config, cloud_storage_config or bigtable_config may be set."

// CheckDelivery refuses a subscription with more than one delivery config.
func (Rules) CheckDelivery(sub driver.GCPSubscription) error {
	if sub.DeliveryConfigs > 1 {
		return cerrors.New(cerrors.InvalidArgument, deliveryConflictMsg)
	}

	return nil
}

// CheckPull refuses a pull from a subscription that does not exist or is
// detached: detaching drops the backlog, and Pub/Sub answers later pulls with
// FAILED_PRECONDITION.
func (Rules) CheckPull(name string, sub *driver.GCPSubscription) error {
	if sub == nil {
		return cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	if sub.Detached {
		return cerrors.Newf(cerrors.FailedPrecondition, "subscription %s is detached", name)
	}

	return nil
}

// CheckSubscriptionUpdate refuses to change a fixed field. Naming one with the
// value it has is fine (https://google.aip.dev/203#immutable). Detached changes
// only through subscriptions.detach.
func (Rules) CheckSubscriptionUpdate(fields []string, current, requested *driver.GCPSubscription) error {
	changed := map[string]bool{
		fieldName:            requested.Name != current.Name,
		fieldTopic:           requested.Topic != current.Topic,
		fieldFilter:          requested.Filter != current.Filter,
		fieldMessageOrdering: requested.EnableMessageOrdering != current.EnableMessageOrdering,
		fieldDetached:        requested.Detached != current.Detached,
	}

	for _, f := range fields {
		if changed[f] {
			return cerrors.Newf(cerrors.InvalidArgument, "field %q is immutable and cannot be updated", f)
		}
	}

	return nil
}
