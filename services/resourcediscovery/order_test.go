package resourcediscovery_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// TestListAllKeepsItsOrder lists many queues several times. A caller that pages
// by position misses a resource when the order changes between two calls.
func TestListAllKeepsItsOrder(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	const queues, rounds = 30, 10

	for i := range queues {
		if _, err := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: fmt.Sprintf("queue-%02d", queues-i)}); err != nil {
			t.Fatal(err)
		}
	}

	engine := resourcediscovery.New("aws", "123456789012", "us-east-1", &resourcediscovery.Drivers{MessageQueue: cloud.SQS})

	for range rounds {
		all, err := engine.ListAll(ctx)
		if err != nil {
			t.Fatal(err)
		}

		arns := make([]string, 0, len(all))
		for i := range all {
			arns = append(arns, all[i].ARN)
		}

		if len(arns) != queues || !slices.IsSorted(arns) {
			t.Fatalf("ListAll returned %d resources in the order %v, want %d by ARN", len(arns), arns, queues)
		}
	}
}
