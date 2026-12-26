package cloudasset_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/cloudasset/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestListReadTimeFollowsClock: assets.list reports the server clock's time
// as its readTime.
func TestListReadTimeFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2019, 4, 5, 6, 7, 8, 0, time.UTC))
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("clock-project"), config.WithClock(fc))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		Storage: cloudP.GCS, ResourceDiscovery: cloudP.ResourceDiscovery, CloudAsset: cloudP.CloudAsset, Operations: cloudP.Operations,
		ProjectID: "clock-project", Clock: fc,
	}))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	client, err := cloudasset.NewService(ctx, sdkconfig.GCP(ts.URL, ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	out, err := client.Assets.List("projects/clock-project").Context(ctx).Do()
	if err != nil {
		t.Fatalf("assets.list: %v", err)
	}

	if want := "2019-04-05T06:07:08Z"; out.ReadTime != want {
		t.Fatalf("readTime = %q, want %q", out.ReadTime, want)
	}
}
