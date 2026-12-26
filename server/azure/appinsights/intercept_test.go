package appinsights_test

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestComponentsObserveChaos: a chaos rule on the Application Insights driver
// reaches an ARM SDK client that writes and reads a component.
func TestComponentsObserveChaos(t *testing.T) {
	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(subID), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, "rg-ai")

	client, err := armresources.NewClient(subID, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	const (
		id  = "/subscriptions/" + subID + "/resourceGroups/rg-ai/providers/Microsoft.Insights/components/ai"
		api = "2020-02-02"
	)

	put := func() error {
		_, err := client.BeginCreateOrUpdateByID(t.Context(), id, api, armresources.GenericResource{
			Location: to.Ptr("eastus"), Kind: to.Ptr("web"), Properties: map[string]any{"Application_Type": "web"},
		}, nil)

		return err
	}
	get := func() error {
		_, err := client.GetByID(t.Context(), id, api, nil)

		return err
	}

	for _, op := range []struct {
		name string
		call func() error
	}{{"CreateOrUpdateComponent", put}, {"GetComponent", get}} {
		rule := engine.Apply(chaos.ProbabilisticFailure("insightscomponents", op.name, errors.New("boom"), 1, time.Hour))
		if err := op.call(); err == nil {
			t.Errorf("%s succeeded under a certain fault", op.name)
		}

		rule.Stop()

		if err := op.call(); err != nil {
			t.Errorf("%s without a fault: %v", op.name, err)
		}
	}
}
