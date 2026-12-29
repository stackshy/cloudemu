package blobstorage

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBlobEventSequencerSnapshot writes the same blob before and after a
// restore: the sequencer of the second event is higher.
func TestBlobEventSequencerSnapshot(t *testing.T) {
	ctx := context.Background()
	receiver := newBlobWebhookReceiver(t)

	writes := 0
	write := func(bm *Mock, body string) string {
		require.NoError(t, bm.PutObject(ctx, "images", "cat.png", []byte(body), "image/png", nil))

		writes++
		events := receiver.wait(t, writes)
		require.Len(t, events, writes)

		var data struct {
			Sequencer string `json:"sequencer"`
		}

		require.NoError(t, json.Unmarshal(events[len(events)-1].Data, &data))

		return data.Sequencer
	}

	src, srcGrid := newWiredMocks(t)
	subscribe(t, srcGrid, "sub1", receiver.URL, nil)
	require.NoError(t, src.CreateBucket(ctx, "images"))
	write(src, "one")
	before := write(src, "two")

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, dstGrid := newWiredMocks(t)
	subscribe(t, dstGrid, "sub1", receiver.URL, nil)
	require.NoError(t, dst.Restore(ctx, seg))
	assert.Greater(t, write(dst, "three"), before)
}
