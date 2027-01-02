package loganalytics_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/operationalinsights/armoperationalinsights"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// NOTE: This slice covers the Log Analytics workspace lifecycle
// (Microsoft.OperationalInsights/workspaces ARM control plane), mapped onto the
// logging driver's log-group lifecycle. The data-plane log-query / ingestion
// API (api.loganalytics.io) is a separate wire surface and is intentionally out
// of scope: put/get log-event round-trips for Azure are exercised via the AWS
// and GCP slices, which drive the same shared driver methods.

const (
	testRG  = "rg-1"
	testSub = "sub-1"
)

func newWorkspacesClient(t *testing.T) (*armoperationalinsights.WorkspacesClient, *httptest.Server) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(clock))
	srv := azureserver.New(azureserver.Drivers{LogAnalytics: cloudP.LogAnalytics})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, testSub, testRG)

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: ts.URL,
				Audience: "https://management.azure.com",
			},
		},
	}

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	client, err := armoperationalinsights.NewWorkspacesClient(testSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewWorkspacesClient: %v", err)
	}

	return client, ts
}

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close() //nolint:errcheck // test cleanup

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

func TestSDKLogAnalyticsWorkspaceLifecycle(t *testing.T) {
	client, _ := newWorkspacesClient(t)
	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, testRG, "logs-ws", armoperationalinsights.Workspace{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("test")},
		Properties: &armoperationalinsights.WorkspaceProperties{
			RetentionInDays: to.Ptr(int32(90)),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	created, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("CreateOrUpdate PollUntilDone: %v", err)
	}

	if created.Name == nil || *created.Name != "logs-ws" {
		t.Fatalf("CreateOrUpdate name = %v, want logs-ws", created.Name)
	}

	got, err := client.Get(ctx, testRG, "logs-ws", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Tags["env"] == nil || *got.Tags["env"] != "test" {
		t.Fatalf("tags = %v, want env=test", got.Tags)
	}

	if got.Properties == nil || got.Properties.RetentionInDays == nil || *got.Properties.RetentionInDays != 90 {
		t.Fatalf("retention = %+v, want 90", got.Properties)
	}

	var names []string

	pager := client.NewListByResourceGroupPager(testRG, nil)
	for pager.More() {
		page, perr := pager.NextPage(ctx)
		if perr != nil {
			t.Fatalf("ListByResourceGroup: %v", perr)
		}

		for _, ws := range page.Value {
			names = append(names, *ws.Name)
		}
	}

	if len(names) != 1 || names[0] != "logs-ws" {
		t.Fatalf("list = %v, want [logs-ws]", names)
	}

	delPoller, err := client.BeginDelete(ctx, testRG, "logs-ws", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Delete PollUntilDone: %v", err)
	}

	_, err = client.Get(ctx, testRG, "logs-ws", nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != 404 {
		t.Fatalf("Get after delete: got %v, want 404", err)
	}
}

func TestSDKLogAnalyticsSubscriptionList(t *testing.T) {
	client, _ := newWorkspacesClient(t)
	ctx := context.Background()

	for _, name := range []string{"ws-a", "ws-b"} {
		poller, err := client.BeginCreateOrUpdate(ctx, testRG, name, armoperationalinsights.Workspace{
			Location: to.Ptr("eastus"),
		}, nil)
		if err != nil {
			t.Fatalf("BeginCreateOrUpdate(%s): %v", name, err)
		}

		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("PollUntilDone(%s): %v", name, err)
		}
	}

	count := 0

	pager := client.NewListPager(nil)
	for pager.More() {
		page, perr := pager.NextPage(ctx)
		if perr != nil {
			t.Fatalf("List: %v", perr)
		}

		count += len(page.Value)
	}

	if count != 2 {
		t.Fatalf("subscription list count = %d, want 2", count)
	}
}

func TestSDKLogAnalyticsErrors(t *testing.T) {
	client, _ := newWorkspacesClient(t)
	ctx := context.Background()

	_, err := client.Get(ctx, testRG, "missing", nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != 404 {
		t.Fatalf("Get(missing): got %v, want 404", err)
	}
}

func TestSDKLogAnalyticsRetentionBounds(t *testing.T) {
	client, _ := newWorkspacesClient(t)
	ctx := context.Background()

	ws := func(days int32) armoperationalinsights.Workspace {
		return armoperationalinsights.Workspace{
			Location:   to.Ptr("eastus"),
			Properties: &armoperationalinsights.WorkspaceProperties{RetentionInDays: to.Ptr(days)},
		}
	}

	for _, days := range []int32{5, 29, 731} {
		_, err := client.BeginCreateOrUpdate(ctx, testRG, "retws", ws(days), nil)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != 400 || respErr.ErrorCode != "InvalidParameter" {
			t.Fatalf("create with retention %d: got %v, want 400 InvalidParameter", days, err)
		}
	}

	poller, err := client.BeginCreateOrUpdate(ctx, testRG, "retws", ws(30), nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	_, err = client.BeginCreateOrUpdate(ctx, testRG, "retws", ws(1000), nil)
	if err == nil {
		t.Fatal("update to retention 1000 accepted")
	}
}

func TestSDKLogAnalyticsValidation(t *testing.T) {
	client, _ := newWorkspacesClient(t)
	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, testRG, "val-ws", armoperationalinsights.Workspace{
		Location: to.Ptr("eastus"),
		Properties: &armoperationalinsights.WorkspaceProperties{
			SKU:             &armoperationalinsights.WorkspaceSKU{Name: to.Ptr(armoperationalinsights.WorkspaceSKUNameEnumPerGB2018)},
			RetentionInDays: to.Ptr(int32(30)),
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("create val-ws: %v", err)
	}

	checkWorkspaceRejections(t, client)
	checkWorkspacePatchRejections(t, client)
	checkWorkspaceUnchangedAndEquivalentLocation(t, client)
}

func checkWorkspaceRejections(t *testing.T, client *armoperationalinsights.WorkspacesClient) {
	t.Helper()

	ctx := context.Background()
	badSKU := armoperationalinsights.WorkspaceSKUNameEnum("Banana")
	badAccess := armoperationalinsights.PublicNetworkAccessType("Maybe")

	cases := []struct {
		label string
		name  string
		body  armoperationalinsights.Workspace
		code  int
		errC  string
	}{
		{
			label: "name too short",
			name:  "abc",
			body:  armoperationalinsights.Workspace{Location: to.Ptr("eastus")},
			code:  http.StatusBadRequest,
			errC:  "InvalidParameter",
		},
		{
			label: "name too long",
			name:  strings.Repeat("a", 64),
			body:  armoperationalinsights.Workspace{Location: to.Ptr("eastus")},
			code:  http.StatusBadRequest,
			errC:  "InvalidParameter",
		},
		{
			label: "location change",
			name:  "val-ws",
			body:  armoperationalinsights.Workspace{Location: to.Ptr("westus")},
			code:  http.StatusConflict,
			errC:  "Conflict",
		},
		{
			label: "invalid SKU",
			name:  "val-ws",
			body: armoperationalinsights.Workspace{
				Location:   to.Ptr("eastus"),
				Properties: &armoperationalinsights.WorkspaceProperties{SKU: &armoperationalinsights.WorkspaceSKU{Name: &badSKU}},
			},
			code: http.StatusBadRequest,
			errC: "InvalidParameter",
		},
		{
			label: "daily quota below -1",
			name:  "val-ws",
			body: armoperationalinsights.Workspace{
				Location:   to.Ptr("eastus"),
				Properties: &armoperationalinsights.WorkspaceProperties{WorkspaceCapping: &armoperationalinsights.WorkspaceCapping{DailyQuotaGb: to.Ptr(-5.0)}},
			},
			code: http.StatusBadRequest,
			errC: "InvalidParameter",
		},
		{
			label: "invalid ingestion access",
			name:  "val-ws",
			body: armoperationalinsights.Workspace{
				Location:   to.Ptr("eastus"),
				Properties: &armoperationalinsights.WorkspaceProperties{PublicNetworkAccessForIngestion: &badAccess},
			},
			code: http.StatusBadRequest,
			errC: "InvalidParameter",
		},
		{
			label: "invalid query access",
			name:  "val-ws",
			body: armoperationalinsights.Workspace{
				Location:   to.Ptr("eastus"),
				Properties: &armoperationalinsights.WorkspaceProperties{PublicNetworkAccessForQuery: &badAccess},
			},
			code: http.StatusBadRequest,
			errC: "InvalidParameter",
		},
	}

	for _, tc := range cases {
		_, err := client.BeginCreateOrUpdate(ctx, testRG, tc.name, tc.body, nil)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != tc.code || respErr.ErrorCode != tc.errC {
			t.Errorf("%s: got %v, want %d %s", tc.label, err, tc.code, tc.errC)
		}
	}
}

func checkWorkspacePatchRejections(t *testing.T, client *armoperationalinsights.WorkspacesClient) {
	t.Helper()

	ctx := context.Background()
	badSKU := armoperationalinsights.WorkspaceSKUNameEnum("Banana")
	badAccess := armoperationalinsights.PublicNetworkAccessType("Maybe")

	cases := []struct {
		label string
		patch armoperationalinsights.WorkspacePatch
	}{
		{
			label: "patch invalid SKU",
			patch: armoperationalinsights.WorkspacePatch{
				Properties: &armoperationalinsights.WorkspaceProperties{SKU: &armoperationalinsights.WorkspaceSKU{Name: &badSKU}},
			},
		},
		{
			label: "patch daily quota below -1",
			patch: armoperationalinsights.WorkspacePatch{
				Properties: &armoperationalinsights.WorkspaceProperties{WorkspaceCapping: &armoperationalinsights.WorkspaceCapping{DailyQuotaGb: to.Ptr(-5.0)}},
			},
		},
		{
			label: "patch invalid ingestion access",
			patch: armoperationalinsights.WorkspacePatch{
				Properties: &armoperationalinsights.WorkspaceProperties{PublicNetworkAccessForIngestion: &badAccess},
			},
		},
		{
			label: "patch invalid query access",
			patch: armoperationalinsights.WorkspacePatch{
				Properties: &armoperationalinsights.WorkspaceProperties{PublicNetworkAccessForQuery: &badAccess},
			},
		},
	}

	for _, tc := range cases {
		_, err := client.Update(ctx, testRG, "val-ws", tc.patch, nil)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusBadRequest || respErr.ErrorCode != "InvalidParameter" {
			t.Errorf("%s: got %v, want 400 InvalidParameter", tc.label, err)
		}
	}
}

func checkWorkspaceUnchangedAndEquivalentLocation(t *testing.T, client *armoperationalinsights.WorkspacesClient) {
	t.Helper()

	ctx := context.Background()

	got, err := client.Get(ctx, testRG, "val-ws", nil)
	if err != nil {
		t.Fatalf("get after rejections: %v", err)
	}

	if got.Location == nil || *got.Location != "eastus" ||
		got.Properties == nil || got.Properties.SKU == nil || got.Properties.SKU.Name == nil ||
		*got.Properties.SKU.Name != armoperationalinsights.WorkspaceSKUNameEnumPerGB2018 ||
		got.Properties.WorkspaceCapping == nil || got.Properties.WorkspaceCapping.DailyQuotaGb == nil ||
		*got.Properties.WorkspaceCapping.DailyQuotaGb != -1 ||
		got.Properties.PublicNetworkAccessForIngestion == nil || *got.Properties.PublicNetworkAccessForIngestion != armoperationalinsights.PublicNetworkAccessTypeEnabled ||
		got.Properties.PublicNetworkAccessForQuery == nil || *got.Properties.PublicNetworkAccessForQuery != armoperationalinsights.PublicNetworkAccessTypeEnabled {
		t.Fatalf("stored workspace mutated after rejected updates: loc=%v props=%+v", got.Location, got.Properties)
	}

	poller, err := client.BeginCreateOrUpdate(ctx, testRG, "val-ws", armoperationalinsights.Workspace{
		Location: to.Ptr("East US"),
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("equivalent location update failed: %v", err)
	}

	got, err = client.Get(ctx, testRG, "val-ws", nil)
	if err != nil {
		t.Fatalf("get after equivalent location update: %v", err)
	}

	if got.Location == nil || *got.Location != "eastus" {
		t.Fatalf("location after equivalent update = %v, want eastus", got.Location)
	}
}
