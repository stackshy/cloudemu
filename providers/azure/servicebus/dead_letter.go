package servicebus

import (
	"math"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// maxDurationSeconds is the longest time.Duration in whole seconds.
const maxDurationSeconds = int(math.MaxInt64 / time.Second)

// seconds converts a count of seconds to a Duration, capped at the longest one
// instead of overflowing into the past.
func seconds(n int) time.Duration {
	return time.Duration(min(n, maxDurationSeconds)) * time.Second
}

// cloneDeadLetterConfig copies a dead-letter config, so a later change to the
// store's delivery limit does not reach the caller's value.
func cloneDeadLetterConfig(c *driver.DeadLetterConfig) *driver.DeadLetterConfig {
	if c == nil {
		return nil
	}

	out := *c

	return &out
}

// linkDeadLetter marks the dead-letter store qd names as a Service Bus store
// and records qd as a source of it.
func (m *Mock) linkDeadLetter(qd *queueData) {
	if qd.dlqConfig == nil {
		return
	}

	_, _ = m.queues.Mutate(qd.dlqConfig.TargetQueueURL, func(p **queueData) error {
		dlq := *p
		dlq.peekLock = true

		if !slices.Contains(dlq.deadLetterSources, qd.info.URL) {
			dlq.deadLetterSources = append(dlq.deadLetterSources, qd.info.URL)
		}

		return nil
	})
}

// sweepDeadLetterSources moves what the source entities of a dead-letter store
// owe it, so a consumer that reads only the dead-letter queue sees a message
// whose last lock lapsed or whose TTL ran out.
func (m *Mock) sweepDeadLetterSources(dlq *queueData) {
	for _, url := range dlq.deadLetterSources {
		if src, ok := m.queues.Get(url); ok {
			m.sweepDeadLetters(src)
		}
	}
}
