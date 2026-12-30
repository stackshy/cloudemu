package loganalytics

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestConcurrentLogEvents writes to one log stream from several goroutines while
// others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentLogEvents(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "race"}); err != nil {
		t.Fatalf("create group: %v", err)
	}

	if _, err := m.CreateLogStream(ctx, "race", "s"); err != nil {
		t.Fatalf("create stream: %v", err)
	}

	now := m.opts.Clock.Now()

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.PutLogEvents(ctx, "race", "s", []driver.LogEvent{{Timestamp: now, Message: fmt.Sprintf("m%d-%d", w, i)}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetLogEvents(ctx, &driver.LogQueryInput{LogGroup: "race", LogStream: "s"})
				_, _ = m.GetLogGroup(ctx, "race")
			}
		}()
	}

	wg.Wait()

	events, err := m.GetLogEvents(ctx, &driver.LogQueryInput{LogGroup: "race", LogStream: "s", Limit: 2 * workers * iterations})
	if err != nil {
		t.Fatalf("get events: %v", err)
	}

	if got := len(events); got != workers*iterations {
		t.Fatalf("events = %d, want %d", got, workers*iterations)
	}
}
