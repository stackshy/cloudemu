package persist_test

import (
	"bytes"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// TestCaptureSharesChunks: a capture holds the very chunk the live state holds,
// and so does the state restored from it, so a checkpoint copies no object body.
func TestCaptureSharesChunks(t *testing.T) {
	ctx := t.Context()
	body := bytes.Repeat([]byte("x"), 1<<10)

	aws := cloudemu.NewAWS()
	must(t, aws.S3.CreateBucket(ctx, "b"), aws.S3.PutObject(ctx, "b", "k", body, "", nil))

	saved, err := persisttest.Capture(ctx, map[string]persist.Services{"aws": snapServices(t, aws)}, persist.Options{IncludeBodies: true})
	must(t, err)

	restored := cloudemu.NewAWS()
	must(t, persist.Apply(ctx, saved, map[string]persist.Services{"aws": snapServices(t, restored)}, nil))

	chunk := saved.Bodies[digestHex(body)]
	if chunk == nil {
		t.Fatal("the capture does not hold the body")
	}

	for name, s3 := range map[string]snapshot.Snapshottable{"live": aws.S3, "restored": restored.S3} {
		frozen, err := s3.Snapshot(ctx, snapshot.Options{IncludeBodies: true})
		must(t, err)

		held := snapshot.BodyTable{}
		_, err = snapshot.Encode(ctx, frozen, held)
		must(t, err)

		if held[digestHex(body)] != chunk {
			t.Errorf("the %s state holds another copy of the body than the capture", name)
		}
	}
}

// TestCaptureSize counts the encoded state and each body once.
func TestCaptureSize(t *testing.T) {
	c := &persist.Capture{Providers: map[string]persist.Segments{"aws": {"s3": []byte(`{}`), "sqs": []byte(`{}`)}}}

	if got := c.Size(); got != 4 {
		t.Errorf("Size = %d, want 4", got)
	}
}
