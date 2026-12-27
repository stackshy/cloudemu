// Package pubsubrules holds the rules of Pub/Sub topics and subscriptions that
// need no stored state. The provider answers with them, and the Pub/Sub handler
// falls back to them for a backend that exposes only the MessageQueue driver.
package pubsubrules

import "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"

var _ driver.GCPRules = Rules{}

// Rules implements driver.GCPRules.
type Rules struct{}
