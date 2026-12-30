package cloudwatchlogs

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestConcurrentLogGroupEventsAndTags writes events to and tags one log group
// from several goroutines while others read it. Stored groups and streams are
// never written in place, so the race detector must stay quiet and no event
// or tag may be lost.
func TestConcurrentLogGroupEventsAndTags(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "hot"}); err != nil {
		t.Fatalf("create log group: %v", err)
	}

	if _, err := m.CreateLogStream(ctx, "hot", "s"); err != nil {
		t.Fatalf("create log stream: %v", err)
	}

	const workers, iterations = 4, 10

	at := m.opts.Clock.Now()

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if err := m.TagLogGroup(ctx, "hot", map[string]string{fmt.Sprintf("k%d-%d", w, i): "v"}); err != nil {
					t.Errorf("tag: %v", err)
					return
				}

				if err := m.PutLogEvents(ctx, "hot", "s", []driver.LogEvent{{Timestamp: at, Message: "m"}}); err != nil {
					t.Errorf("put events: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetLogEvents(ctx, &driver.LogQueryInput{LogGroup: "hot"})
				_, _ = m.ListLogStreams(ctx, "hot")
				_, _ = m.ListLogGroupTags(ctx, "hot")
			}
		}()
	}

	wg.Wait()

	tags, err := m.ListLogGroupTags(ctx, "hot")
	if err != nil {
		t.Fatalf("list tags: %v", err)
	}

	if len(tags) != workers*iterations {
		t.Fatalf("tags = %d, want %d", len(tags), workers*iterations)
	}

	events, err := m.GetLogEvents(ctx, &driver.LogQueryInput{LogGroup: "hot", LogStream: "s"})
	if err != nil {
		t.Fatalf("get events: %v", err)
	}

	if len(events) != workers*iterations {
		t.Fatalf("events = %d, want %d", len(events), workers*iterations)
	}
}
