package azure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var errQueueStorageRule = errors.New("rule on queuestorage")

// nativeRule fails every call whose native label is native.
type nativeRule struct{ native string }

func (r nativeRule) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Native == r.native {
		return errQueueStorageRule
	}

	return next(ctx)
}

// TestQueueStorageLabel: Queue Storage and Service Bus are one mock package,
// so only the native label tells their calls apart. A rule on
// "queuestorage" fails Queue Storage calls and leaves Service Bus alone.
func TestQueueStorageLabel(t *testing.T) {
	p := azure.New(config.WithInterceptors(nativeRule{native: "queuestorage"}))
	ctx := context.Background()

	if _, err := p.QueueStorage.CreateQueue(ctx, mqdriver.QueueConfig{Name: "orders"}); !errors.Is(err, errQueueStorageRule) {
		t.Fatalf("QueueStorage.CreateQueue = %v, want the rule's error", err)
	}

	if _, err := p.ServiceBus.CreateQueue(ctx, mqdriver.QueueConfig{Name: "orders"}); err != nil {
		t.Fatalf("ServiceBus.CreateQueue under a queuestorage rule: %v", err)
	}
}
