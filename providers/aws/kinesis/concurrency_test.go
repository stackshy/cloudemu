package kinesis_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/kinesis/driver"
)

// TestConcurrentStreamRaceFree puts records and tags on one stream while other
// goroutines describe it. A stored stream is never written in place, so the
// race detector must stay quiet and every record gets its own sequence number.
func TestConcurrentStreamRaceFree(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)

	if err := m.CreateStream(ctx, driver.CreateStreamInput{StreamName: "s", ShardCount: 1}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	const workers, iterations = 8, 25

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seqs = map[string]bool{}
	)

	for w := 0; w < workers; w++ {
		wg.Add(2)

		go func(w int) {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				res, err := m.PutRecord(ctx, driver.PutRecordInput{StreamName: "s", PartitionKey: "k", Data: []byte("d")})
				if err != nil {
					t.Errorf("PutRecord: %v", err)
					return
				}

				mu.Lock()
				seqs[res.SequenceNumber] = true
				mu.Unlock()

				_ = m.AddTagsToStream(ctx, "s", "", map[string]string{fmt.Sprintf("k%d", w): "v"})
			}
		}(w)

		go func() {
			defer wg.Done()

			for i := 0; i < iterations; i++ {
				_, _ = m.DescribeStreamSummary(ctx, "s", "")
				_, _, _ = m.ListTagsForStream(ctx, "s", "", "", 0)
			}
		}()
	}

	wg.Wait()

	if len(seqs) != workers*iterations {
		t.Fatalf("distinct sequence numbers = %d, want %d", len(seqs), workers*iterations)
	}
}
