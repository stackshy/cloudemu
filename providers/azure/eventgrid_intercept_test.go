package azure_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// TestEventGridNamespacesRunTheInterceptorChain: a recorder sees, and an
// injected error stops, a read and a write of the namespaces, their topics,
// their event subscriptions and their queues.
func TestEventGridNamespacesRunTheInterceptorChain(t *testing.T) {
	ctx := t.Context()
	spy := &drivertest.Spy{}

	var api driver.EventGrid = azure.New(config.WithInterceptors(spy)).EventGrid

	ns := driver.EventGridRef{Subscription: "s", ResourceGroup: "g", Name: "ns"}

	calls := []struct {
		op   string
		call func() error
	}{
		{"PutNamespace", func() error {
			_, _, err := api.PutNamespace(ctx, ns, driver.EventGridNamespaceInput{Location: "eastus"})
			return err
		}},
		{"GetNamespace", func() error { _, err := api.GetNamespace(ctx, ns); return err }},
		{"ListNamespaces", func() error { _, err := api.ListNamespaces(ctx, "s", ""); return err }},
		{"NamespaceKeys", func() error { _, err := api.NamespaceKeys(ctx, ns); return err }},
		{"RegenerateNamespaceKey", func() error { _, err := api.RegenerateNamespaceKey(ctx, ns, driver.EventGridKey1); return err }},
		{"PutNamespaceTopic", func() error { _, _, err := api.PutNamespaceTopic(ctx, ns, "orders", nil); return err }},
		{"GetNamespaceTopic", func() error { _, err := api.GetNamespaceTopic(ctx, ns, "orders"); return err }},
		{"PutNamespaceSubscription", func() error { _, _, err := api.PutNamespaceSubscription(ctx, ns, "orders", "q", nil); return err }},
		{"GetNamespaceSubscription", func() error { _, err := api.GetNamespaceSubscription(ctx, ns, "orders", "q"); return err }},
		{"PublishToNamespaceTopic", func() error {
			return api.PublishToNamespaceTopic(ctx, "ns", "orders", []driver.EventGridPublishedEvent{{Raw: []byte(`{}`), Type: "a"}})
		}},
		{"ReceiveFromNamespaceSubscription", func() error {
			_, err := api.ReceiveFromNamespaceSubscription(ctx, "ns", "orders", "q", 1)
			return err
		}},
		{"DeleteNamespaceSubscription", func() error { _, err := api.DeleteNamespaceSubscription(ctx, ns, "orders", "q"); return err }},
		{"DeleteNamespaceTopic", func() error { _, err := api.DeleteNamespaceTopic(ctx, ns, "orders"); return err }},
		{"DeleteNamespace", func() error { _, err := api.DeleteNamespace(ctx, ns); return err }},
	}

	for _, tc := range calls {
		spy.Take()
		require.NoError(t, tc.call(), tc.op)
		assert.Equal(t, []string{tc.op}, spy.Take())

		spy.Fail(tc.op, cerrors.New(cerrors.Unavailable, "injected"))
		assert.Equal(t, cerrors.Unavailable, cerrors.GetCode(tc.call()), tc.op)
		spy.Fail(tc.op, nil)
	}
}
