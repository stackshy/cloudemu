package functions_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKSiteLastModified: lastModifiedTimeUtc is the time of the last write,
// not of the read that returns it.
func TestSDKSiteLastModified(t *testing.T) {
	const site = "sdk-modified"

	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(clk))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Functions: cloudP.Functions}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts.Client(), ts.URL, subID, rgName)

	client, ctx := newWebAppsClient(t, ts), t.Context()

	createSite(t, ctx, client, site, armappservice.Site{
		Location:   to.Ptr("eastus"),
		Properties: &armappservice.SiteProperties{SiteConfig: &armappservice.SiteConfig{}},
	})

	want := clk.Now()
	check := func(step string) {
		t.Helper()

		got, err := client.Get(ctx, rgName, site, nil)
		if err != nil {
			t.Fatalf("%s: Get: %v", step, err)
		}

		if have := got.Properties.LastModifiedTimeUTC; have == nil || !have.Equal(want) {
			t.Errorf("%s: lastModifiedTimeUtc = %v, want %v", step, have, want)
		}
	}

	clk.Advance(time.Hour)
	check("a later read")

	if _, err := client.Stop(ctx, rgName, site, nil); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	want = clk.Now()

	clk.Advance(time.Hour)
	check("after a stop")
}
