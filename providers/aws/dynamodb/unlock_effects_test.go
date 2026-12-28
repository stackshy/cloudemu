package dynamodb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

type reentrantStream struct {
	lifecycletest.Reentrant
	inRequest bool
}

func (s *reentrantStream) DeliverEventSourceBatch(ctx context.Context, _ string, _ []byte) (bool, error) {
	s.inRequest = s.inRequest || driver.RequestScopeFrom(ctx) != nil
	s.Called(ctx)

	return true, nil
}

func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	stream := &reentrantStream{}
	stream.Back = func(ctx context.Context) { _ = m.PutItem(ctx, "audit", map[string]any{"pk": "1"}) }
	m.SetStreamInvoker(stream)

	newHashTable(m, "audit")

	if err := m.CreateTable(context.Background(), driver.TableConfig{
		Name: "t", PartitionKey: "pk", StreamEnabled: true, StreamViewType: ViewNewAndOld,
	}); err != nil {
		t.Fatal(err)
	}

	items := []map[string]any{{"pk": "1"}, {"pk": "2"}}

	for name, call := range map[string]func(ctx context.Context) error{
		"put":      func(ctx context.Context) error { return m.PutItem(ctx, "t", items[0]) },
		"batch":    func(ctx context.Context) error { return m.BatchPutItems(ctx, "t", items) },
		"transact": func(ctx context.Context) error { return m.TransactWriteItems(ctx, "t", items, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			before := stream.Calls()

			lifecycletest.Deferred(t, &stream.Reentrant, func(ctx context.Context) error {
				scoped, finish := driver.WithRequestScope(ctx, "BatchWriteItem")
				defer finish()

				return call(scoped)
			})

			if n := stream.Calls() - before; n != 1 {
				t.Errorf("deliveries = %d, want one batch per write call", n)
			}
		})
	}

	if stream.inRequest {
		t.Error("the Lambda's own writes count as part of the caller's batch request")
	}
}

// TestTransactWritesDeliverAfterUnlock calls the mock without a boundary, where
// an effect runs at once.
func TestTransactWritesDeliverAfterUnlock(t *testing.T) {
	put := driver.TransactOp{Kind: driver.TransactPut, Table: "t", Item: map[string]any{"pk": "1"}}

	for name, call := range map[string]func(ctx context.Context, m *Mock) error{
		"TransactWriteItems": func(ctx context.Context, m *Mock) error {
			return m.TransactWriteItems(ctx, "t", []map[string]any{{"pk": "1"}}, nil)
		},
		"TransactWrite": func(ctx context.Context, m *Mock) error {
			return m.TransactWrite(ctx, []driver.TransactOp{put}, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			stream := &reentrantStream{}
			stream.Back = func(ctx context.Context) { _ = m.PutItem(ctx, "audit", map[string]any{"pk": "1"}) }
			m.SetStreamInvoker(stream)

			newHashTable(m, "audit")

			if err := m.CreateTable(context.Background(), driver.TableConfig{
				Name: "t", PartitionKey: "pk", StreamEnabled: true, StreamViewType: ViewNewAndOld,
			}); err != nil {
				t.Fatal(err)
			}

			lifecycletest.Returns(t, &stream.Reentrant, func(context.Context) error {
				return call(context.Background(), m)
			})
		})
	}
}
