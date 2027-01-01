package monitor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// locationRecorder keeps the Location header of every response that has one.
type locationRecorder struct {
	mu   sync.Mutex
	locs []string
}

func (l *locationRecorder) Do(req *policy.Request) (*http.Response, error) {
	resp, err := req.Next()
	if err == nil && resp.Header.Get("Location") != "" {
		l.mu.Lock()
		l.locs = append(l.locs, resp.Header.Get("Location"))
		l.mu.Unlock()
	}

	return resp, err
}

func (l *locationRecorder) last(t *testing.T) string {
	t.Helper()

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.locs) == 0 {
		t.Fatal("no Location header recorded")
	}

	return l.locs[len(l.locs)-1]
}

// TestTestNotificationIDsAreNumericAndUnique sends two test notifications
// with the armmonitor SDK and reads each back by the id in its Location
// header. Ids are decimal and come from the id counter, not from the clock,
// so they stay unique when the provider clock is set back between the sends.
func TestTestNotificationIDsAreNumericAndUnique(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"), config.WithClock(clk))))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	rec := &locationRecorder{}
	opts := armClientOptions(ts)
	opts.PerCallPolicies = append(opts.PerCallPolicies, rec)

	c, err := armmonitor.NewActionGroupsClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	admin := []*armmonitor.EmailReceiver{{Name: to.Ptr("admin"), EmailAddress: to.Ptr("a@example.com")}}

	if _, err := c.CreateOrUpdate(ctx, "rg-1", "ag1", armmonitor.ActionGroupResource{
		Location:   to.Ptr("global"),
		Properties: &armmonitor.ActionGroup{GroupShortName: to.Ptr("ag1"), Enabled: to.Ptr(true), EmailReceivers: admin},
	}, nil); err != nil {
		t.Fatal(err)
	}

	body := armmonitor.NotificationRequestBody{AlertType: to.Ptr("budget"), EmailReceivers: admin}
	ids := make([]string, 0, 2)

	for i := range 2 {
		if i > 0 {
			clk.Set(clk.Now().Add(-time.Nanosecond))
		}

		poller, err := c.BeginCreateNotificationsAtActionGroupResourceLevel(ctx, "rg-1", "ag1", body, nil)
		if err != nil {
			t.Fatal(err)
		}

		ids = append(ids, notificationID(t, rec.last(t)))

		if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Second}); err != nil {
			t.Fatal(err)
		}
	}

	if ids[0] == ids[1] {
		t.Fatalf("both notifications got id %s", ids[0])
	}

	for _, id := range ids {
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			t.Fatalf("notification id %q is not a decimal number", id)
		}

		got, err := c.GetTestNotificationsAtActionGroupResourceLevel(ctx, "rg-1", "ag1", id, nil)
		if err != nil {
			t.Fatalf("get notification %s: %v", id, err)
		}

		if deref(got.State) != "Complete" || len(got.ActionDetails) != 1 {
			t.Fatalf("notification %s = %+v", id, got.TestNotificationDetailsResponse)
		}
	}
}

// notificationID is the last path segment of a notificationStatus Location.
func notificationID(t *testing.T, loc string) string {
	t.Helper()

	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("Location %q: %v", loc, err)
	}

	if path.Base(path.Dir(u.Path)) != "notificationStatus" {
		t.Fatalf("Location %q does not name a notificationStatus", loc)
	}

	return path.Base(u.Path)
}
