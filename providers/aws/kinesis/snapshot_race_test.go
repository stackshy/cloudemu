package kinesis_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// TestSnapshotDuringWrites takes snapshots while records and tags change:
// the streams in a snapshot are copies, so the race detector stays quiet.
func TestSnapshotDuringWrites(t *testing.T) {
	m := newMock(t)

	if err := m.CreateStream(t.Context(), driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	const writers, iterations = 4, 50

	var wg sync.WaitGroup

	for w := range writers {
		wg.Go(func() {
			for i := range iterations {
				if _, err := m.PutRecord(t.Context(), driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("d")}); err != nil {
					t.Errorf("PutRecord: %v", err)
				}

				if err := m.AddTagsToStream(t.Context(), "s", "", map[string]string{fmt.Sprintf("k%d", w): fmt.Sprint(i)}); err != nil {
					t.Errorf("AddTagsToStream: %v", err)
				}
			}
		})
	}

	wg.Go(func() {
		for range iterations {
			if _, err := m.Snapshot(t.Context(), snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}
		}
	})

	wg.Wait()
}
