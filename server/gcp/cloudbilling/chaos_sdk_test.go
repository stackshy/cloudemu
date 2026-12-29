package cloudbilling_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/cloudbilling/v1"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestChaosReachesCloudBilling proves a wire call runs the provider's
// interceptors: an outage of the service fails the call, and nothing is
// written.
func TestChaosReachesCloudBilling(t *testing.T) {
	ctx := context.Background()
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)

	svc := newBillingService(t, ts.URL)
	outage := engine.Apply(chaos.ServiceOutage("cloudbilling", time.Hour))

	_, err := svc.Projects.UpdateBillingInfo("projects/demo", &cloudbilling.ProjectBillingInfo{
		BillingAccountName: seedAccount,
	}).Context(ctx).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code < http.StatusInternalServerError {
		t.Fatalf("link during an outage: %v, want a server error", err)
	}

	outage.Stop()

	info, err := svc.Projects.GetBillingInfo("projects/demo").Context(ctx).Do()
	if err != nil || info.BillingEnabled {
		t.Fatalf("billing info after the outage = %+v, %v; want no link", info, err)
	}
}
