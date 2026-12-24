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

// linkDeadLetter marks a store with a dead-letter config, and the dead-letter
// store it names, as Service Bus stores, and records the first as a source of
// the second.
func (m *Mock) linkDeadLetter(qd *queueData) {
	if qd.dlqConfig == nil {
		return
	}

	qd.mu.Lock()
	qd.peekLock = true
	target := qd.dlqConfig.TargetQueueURL
	qd.mu.Unlock()

	dlq, ok := m.queues.Get(target)
	if !ok {
		return
	}

	dlq.mu.Lock()
	defer dlq.mu.Unlock()

	dlq.peekLock = true

	if !slices.Contains(dlq.deadLetterSources, qd.info.URL) {
		dlq.deadLetterSources = append(dlq.deadLetterSources, qd.info.URL)
	}
}

// sweepDeadLetterSources moves what the source entities of a dead-letter store
// owe it, so a consumer that reads only the dead-letter queue sees a message
// whose last lock lapsed or whose TTL ran out. The caller holds no store lock:
// a source is always locked before its dead-letter store.
func (m *Mock) sweepDeadLetterSources(dlq *queueData) {
	dlq.mu.Lock()
	sources := slices.Clone(dlq.deadLetterSources)
	dlq.mu.Unlock()

	now := m.opts.Clock.Now()

	for _, url := range sources {
		src, ok := m.queues.Get(url)
		if !ok {
			continue
		}

		src.mu.Lock()
		m.sweepDeadLetters(src, now)
		src.mu.Unlock()
	}
}
