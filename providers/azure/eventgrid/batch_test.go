package eventgrid

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func TestBatchOverOneMegabyteIsRefused(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if err := m.CheckBatchSize(maxBatchBytes); err != nil {
		t.Fatalf("a batch of 1 MB: %v", err)
	}

	large := strings.Repeat("x", maxBatchBytes+1)

	_, err := m.PutEvents(ctx, []driver.Event{{EventBus: "t", Detail: large}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("PutEvents over 1 MB: %v, want InvalidArgument", err)
	}

	err = m.PublishToNamespaceTopic(ctx, "ns", "t", []driver.EventGridPublishedEvent{{Raw: []byte(large)}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("PublishToNamespaceTopic over 1 MB: %v, want InvalidArgument", err)
	}

	// Two events of 1 MB together are over it as the JSON array they travel in.
	half := []byte(strings.Repeat("x", maxBatchBytes/2))

	err = m.PublishToNamespaceTopic(ctx, "ns", "t", []driver.EventGridPublishedEvent{{Raw: half}, {Raw: half}})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("PublishToNamespaceTopic of an array over 1 MB: %v, want InvalidArgument", err)
	}
}
