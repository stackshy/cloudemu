package azure

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azeventgrid"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const (
	gridTestPath     = "/providers/Microsoft.EventGrid/topics/keyed-topic"
	gridTestAPI      = "2022-06-15"
	gridTestEndpoint = "https://keyed-topic.eastus-1.eventgrid.azure.net/api/events"
)

// gridTopic creates the topic and returns its first key.
func (e *dataPlaneAuthEnv) gridTopic(properties string) string {
	e.t.Helper()

	e.arm(http.MethodPut, gridTestPath, gridTestAPI, `{"location":"eastus","properties":{`+properties+`}}`)
	key, _ := e.arm(http.MethodPost, gridTestPath+"/listKeys", gridTestAPI, "")["key1"].(string)

	return key
}

func (e *dataPlaneAuthEnv) gridOptions() *azeventgrid.ClientOptions {
	return &azeventgrid.ClientOptions{ClientOptions: azcore.ClientOptions{Transport: e, Retry: policy.RetryOptions{MaxRetries: -1}}}
}

func publishOne(c *azeventgrid.Client, err error) error {
	if err != nil {
		return err
	}

	_, err = c.PublishEvents(context.Background(), []azeventgrid.Event{{
		ID: to.Ptr("e1"), Subject: to.Ptr("orders/1"), EventType: to.Ptr("Order.Created"),
		EventTime: to.Ptr(time.Now()), Data: map[string]int{"total": 1}, DataVersion: to.Ptr("1.0"),
	}}, nil)

	return err
}

func (e *dataPlaneAuthEnv) publishWithToken(audience string) error {
	return publishOne(azeventgrid.NewClient(gridTestEndpoint, sdkconfig.AzureTokenCredential(e.token(audience)), e.gridOptions()))
}

// TestEventGridTokenAudience: a topic takes an Entra token for Event Grid only.
func TestEventGridTokenAudience(t *testing.T) {
	e := newDataPlaneAuthEnv(t, true)
	e.gridTopic("")

	if err := e.publishWithToken("https://eventgrid.azure.net"); err != nil {
		t.Errorf("token for Event Grid: %v", err)
	}

	for _, aud := range []string{vaultAudience, armTokenAudience} {
		if got := sdkStatus(e.publishWithToken(aud)); got != http.StatusUnauthorized {
			t.Errorf("token for %s: status = %d, want 401", aud, got)
		}
	}
}
