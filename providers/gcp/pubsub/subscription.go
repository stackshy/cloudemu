package pubsub

import (
	"github.com/stackshy/cloudemu/v2/internal/pubsubrules"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.GCPExtras = (*Mock)(nil)

// CheckDelivery refuses a subscription with more than one delivery config.
func (*Mock) CheckDelivery(sub driver.GCPSubscription) error {
	return pubsubrules.Rules{}.CheckDelivery(sub)
}

// CheckPull refuses a pull from a subscription that does not exist or is
// detached.
func (*Mock) CheckPull(name string, sub *driver.GCPSubscription) error {
	return pubsubrules.Rules{}.CheckPull(name, sub)
}

// CheckSubscriptionUpdate refuses to change a fixed field of a subscription.
func (*Mock) CheckSubscriptionUpdate(fields []string, current, requested *driver.GCPSubscription) error {
	return pubsubrules.Rules{}.CheckSubscriptionUpdate(fields, current, requested)
}

// CheckLabels enforces the label count, key and value limits.
func (*Mock) CheckLabels(labels map[string]string) error {
	return pubsubrules.Rules{}.CheckLabels(labels)
}

// ParseUpdateMask splits a field mask into lowerCamelCase paths and refuses one
// that names no field of the resource.
func (*Mock) ParseUpdateMask(resource, mask string) ([]string, error) {
	return pubsubrules.Rules{}.ParseUpdateMask(resource, mask)
}

// ResolveSeekTime resolves a seek to a time.
func (*Mock) ResolveSeekTime(seek *driver.GCPSeek) (*driver.GCPSeekTarget, error) {
	return pubsubrules.Rules{}.ResolveSeekTime(seek)
}
