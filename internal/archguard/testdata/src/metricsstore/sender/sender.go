// archguard:path providers/aws/sender
package sender

import (
	"time"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// price has a time and a number, but this package takes no metrics.
type price struct {
	at    time.Time
	value float64
}

// batch is built and sent in one call.
type batch struct{ data []mondriver.MetricDatum }

type pending struct {
	data []mondriver.MetricDatum // want
}

type Mock struct {
	history []price
	unsent  map[string]*pending
}

func (m *Mock) publish(b *batch) { b.data = nil }
