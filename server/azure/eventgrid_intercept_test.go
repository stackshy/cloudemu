package azure_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestEventGridNamespacesObserveChaos: a chaos rule on a namespace operation
// reaches an ARM SDK client that writes and reads namespaces and their topics.
func TestEventGridNamespacesObserveChaos(t *testing.T) {
	const (
		sub   = "00000000-0000-0000-0000-000000000001"
		group = "rg-chaos"
	)

	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewAzure(config.WithAccountID(sub), config.WithInterceptors(engine))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	cf, err := armeventgrid.NewClientFactory(sub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	groups, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(t.Context(), group, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	namespaces, topics := cf.NewNamespacesClient(), cf.NewNamespaceTopicsClient()

	ops := []struct {
		operation string
		call      func(ctx context.Context) error
	}{
		{"PutNamespace", func(ctx context.Context) error {
			_, err := namespaces.BeginCreateOrUpdate(ctx, group, "ns", armeventgrid.Namespace{Location: to.Ptr("eastus")}, nil)
			return err
		}},
		{"GetNamespace", func(ctx context.Context) error {
			_, err := namespaces.Get(ctx, group, "ns", nil)
			return err
		}},
		{"NamespaceKeys", func(ctx context.Context) error {
			_, err := namespaces.ListSharedAccessKeys(ctx, group, "ns", nil)
			return err
		}},
		{"PutNamespaceTopic", func(ctx context.Context) error {
			_, err := topics.BeginCreateOrUpdate(ctx, group, "ns", "orders",
				armeventgrid.NamespaceTopic{Properties: &armeventgrid.NamespaceTopicProperties{}}, nil)

			return err
		}},
		{"GetNamespaceTopic", func(ctx context.Context) error {
			_, err := topics.Get(ctx, group, "ns", "orders", nil)
			return err
		}},
	}

	for _, op := range ops {
		rule := engine.Apply(chaos.ProbabilisticFailure("eventbus", op.operation, errors.New("boom"), 1, time.Hour))
		if err := op.call(t.Context()); err == nil {
			t.Errorf("%s succeeded under a certain fault", op.operation)
		}

		rule.Stop()

		if err := op.call(t.Context()); err != nil {
			t.Errorf("%s without a fault: %v", op.operation, err)
		}
	}
}
