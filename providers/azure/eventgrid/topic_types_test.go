package eventgrid

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
)

func TestTopicTypes(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	types, err := m.ListTopicTypes(ctx)
	if err != nil || len(types) == 0 {
		t.Fatalf("list: %d types, %v", len(types), err)
	}

	got, err := m.GetTopicType(ctx, "microsoft.eventhub.NAMESPACES")
	if err != nil {
		t.Fatal(err)
	}

	if got.Name != "Microsoft.EventHub.Namespaces" || got.EventTypes[0] != "Microsoft.EventHub.CaptureFileCreated" {
		t.Errorf("got %+v", got)
	}

	_, err = m.GetTopicType(ctx, "none")
	if !errors.IsNotFound(err) || errors.Message(err) != "The topic type 'none' was not found." {
		t.Errorf("unknown topic type: %v", err)
	}
}
