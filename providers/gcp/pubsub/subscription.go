package pubsub

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.GCPExtras = (*Mock)(nil)

const deliveryConflictMsg = "Only one of push_config, bigquery_config, cloud_storage_config or bigtable_config may be set."

// CheckDelivery refuses a subscription with more than one delivery config.
func (*Mock) CheckDelivery(sub driver.GCPSubscription) error {
	if sub.DeliveryConfigs > 1 {
		return cerrors.New(cerrors.InvalidArgument, deliveryConflictMsg)
	}

	return nil
}

// CheckPull refuses a pull from a subscription that does not exist or is
// detached: detaching drops the backlog, and Pub/Sub answers later pulls with
// FAILED_PRECONDITION.
func (*Mock) CheckPull(name string, sub *driver.GCPSubscription) error {
	if sub == nil {
		return cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
	}

	if sub.Detached {
		return cerrors.Newf(cerrors.FailedPrecondition, "subscription %s is detached", name)
	}

	return nil
}
