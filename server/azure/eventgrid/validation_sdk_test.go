package eventgrid_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

// isValidation reports the validation request of a new webhook subscription,
// which receivers that look only at events answer and skip.
func isValidation(r *http.Request) bool {
	return r.Header.Get("Aeg-Event-Type") == "SubscriptionValidation"
}

func TestSDKWebHookGetsValidationEvent(t *testing.T) {
	cf, _ := newEGFactory(t)
	ctx := context.Background()
	mkTopicLoc(t, cf.NewTopicsClient(), "valid", "eastus")

	got := make(chan http.Header, 2)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got <- r.Header.Clone() }))
	t.Cleanup(hook.Close)

	poller, err := cf.NewTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, testRG, "valid", "audit",
		armeventgrid.EventSubscription{
			Properties: &armeventgrid.EventSubscriptionProperties{
				Destination: &armeventgrid.WebHookEventSubscriptionDestination{
					EndpointType: to.Ptr(armeventgrid.EndpointTypeWebHook),
					Properties: &armeventgrid.WebHookEventSubscriptionDestinationProperties{
						EndpointURL: to.Ptr(hook.URL),
					},
				},
			},
		}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("create subscription: %v", err)
	}

	select {
	case h := <-got:
		if !isValidation(&http.Request{Header: h}) || h.Get("Aeg-Subscription-Name") != "AUDIT" {
			t.Fatalf("first request headers: %v", h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no validation request")
	}
}
