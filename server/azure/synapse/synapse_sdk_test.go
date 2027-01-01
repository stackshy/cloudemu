package synapse_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	subID  = "00000000-0000-0000-0000-000000000000"
	rgName = "rg-synapse"
	wsName = "test-workspace"
)

func clientOpts(ts *httptest.Server) *arm.ClientOptions {
	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		},
	}

	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: myCloud, Transport: ts.Client(),
		Retry: policy.RetryOptions{MaxRetries: -1},
	}}
}

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{SubscriptionID: subID, IAM: cloudP.IAM, Synapse: cloudP.Synapse})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, subID, rgName)

	return ts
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
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

// drainPager walks an armsynapse pager to exhaustion, collecting one string per
// item via take. It abstracts over the distinct generic pager types the SDK
// returns for each list operation.
func drainPager[R any](
	t *testing.T, ctx context.Context,
	more func() bool, next func(context.Context) (R, error), take func(R) []string,
) []string {
	t.Helper()

	var names []string

	for more() {
		page, err := next(ctx)
		if err != nil {
			t.Fatalf("list page: %v", err)
		}

		names = append(names, take(page)...)
	}

	return names
}

func assertNames(t *testing.T, what string, got []string, want string) {
	t.Helper()

	if len(got) != 1 || got[0] != want {
		t.Fatalf("%s = %v, want [%s]", what, got, want)
	}
}

// TestSDKSynapseLifecycle drives the full Synapse control plane with the real
// armsynapse SDK: workspace create (poller must complete, not hang) -> SQL pool
// create/pause/resume -> Spark (big data) pool create -> integration runtime
// create/start/stop -> get/list at each level -> workspace delete.
func TestSDKSynapseLifecycle(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	wsClient, err := armsynapse.NewWorkspacesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewWorkspacesClient: %v", err)
	}

	createWorkspace(t, ctx, wsClient)
	assertWorkspaceListed(t, ctx, wsClient)

	sqlLifecycle(t, ctx, ts)
	bigDataLifecycle(t, ctx, ts)
	intRuntimeLifecycle(t, ctx, ts)

	deleteWorkspace(t, ctx, wsClient)
}

func createWorkspace(t *testing.T, ctx context.Context, c *armsynapse.WorkspacesClient) {
	t.Helper()

	poller, err := c.BeginCreateOrUpdate(ctx, rgName, wsName, armsynapse.Workspace{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("test")},
		Properties: &armsynapse.WorkspaceProperties{
			DefaultDataLakeStorage: &armsynapse.DataLakeStorageAccountDetails{
				AccountURL: to.Ptr("https://lake.dfs.core.windows.net"),
				Filesystem: to.Ptr("synapsefs"),
			},
			SQLAdministratorLogin:    to.Ptr("sqladmin"),
			ManagedResourceGroupName: to.Ptr("mrg-synapse"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate workspace: %v", err)
	}

	// PollUntilDone must terminate: the sync 201 body carries
	// provisioningState=Succeeded, so the poller does not hang.
	res, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("poll workspace create: %v", err)
	}

	if res.Properties == nil || res.Properties.ProvisioningState == nil ||
		*res.Properties.ProvisioningState != "Succeeded" {
		t.Fatalf("workspace provisioningState = %v, want Succeeded", res.Properties)
	}

	got, err := c.Get(ctx, rgName, wsName, nil)
	if err != nil {
		t.Fatalf("Get workspace: %v", err)
	}

	if got.Tags["env"] == nil || *got.Tags["env"] != "test" {
		t.Fatalf("workspace tags = %v, want env=test", got.Tags)
	}

	if got.Properties == nil || got.Properties.SQLAdministratorLogin == nil ||
		*got.Properties.SQLAdministratorLogin != "sqladmin" {
		t.Fatalf("sqlAdministratorLogin = %v, want sqladmin", got.Properties)
	}

	if len(got.Properties.ConnectivityEndpoints) == 0 {
		t.Fatalf("connectivityEndpoints empty, want minted dev/web/sql endpoints")
	}
}

func assertWorkspaceListed(t *testing.T, ctx context.Context, c *armsynapse.WorkspacesClient) {
	t.Helper()

	byRG := c.NewListByResourceGroupPager(rgName, nil)
	assertNames(t, "workspaces (by RG)", drainPager(t, ctx, byRG.More, byRG.NextPage,
		func(p armsynapse.WorkspacesClientListByResourceGroupResponse) []string {
			return workspaceNames(p.Value)
		}), wsName)

	bySub := c.NewListPager(nil)
	assertNames(t, "workspaces (by sub)", drainPager(t, ctx, bySub.More, bySub.NextPage,
		func(p armsynapse.WorkspacesClientListResponse) []string { return workspaceNames(p.Value) }), wsName)
}

func workspaceNames(items []*armsynapse.Workspace) []string {
	names := make([]string, 0, len(items))
	for _, ws := range items {
		names = append(names, *ws.Name)
	}

	return names
}

func deleteWorkspace(t *testing.T, ctx context.Context, c *armsynapse.WorkspacesClient) {
	t.Helper()

	poller, err := c.BeginDelete(ctx, rgName, wsName, nil)
	if err != nil {
		t.Fatalf("BeginDelete workspace: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll workspace delete: %v", err)
	}

	if _, err := c.Get(ctx, rgName, wsName, nil); err == nil {
		t.Fatal("post-delete Get returned nil error, want NotFound")
	}
}

func sqlLifecycle(t *testing.T, ctx context.Context, ts *httptest.Server) {
	t.Helper()

	const poolName = "dwpool"

	c, err := armsynapse.NewSQLPoolsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewSQLPoolsClient: %v", err)
	}

	createPoller, err := c.BeginCreate(ctx, rgName, wsName, poolName, armsynapse.SQLPool{
		Location:   to.Ptr("eastus"),
		SKU:        &armsynapse.SKU{Name: to.Ptr("DW100c"), Tier: to.Ptr("DataWarehouse")},
		Properties: &armsynapse.SQLPoolResourceProperties{Collation: to.Ptr("SQL_Latin1_General_CP1_CI_AS")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate SQL pool: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll SQL pool create: %v", err)
	}

	got, err := c.Get(ctx, rgName, wsName, poolName, nil)
	if err != nil {
		t.Fatalf("Get SQL pool: %v", err)
	}

	if got.SKU == nil || got.SKU.Name == nil || *got.SKU.Name != "DW100c" {
		t.Fatalf("SQL pool sku = %v, want DW100c", got.SKU)
	}

	assertSQLStatus(t, "pause", pausePool(t, ctx, c, poolName), "Paused")
	assertSQLStatus(t, "resume", resumePool(t, ctx, c, poolName), "Online")

	pager := c.NewListByWorkspacePager(rgName, wsName, nil)
	assertNames(t, "SQL pools", drainPager(t, ctx, pager.More, pager.NextPage,
		func(p armsynapse.SQLPoolsClientListByWorkspaceResponse) []string { return sqlPoolNames(p.Value) }), poolName)

	delPoller, err := c.BeginDelete(ctx, rgName, wsName, poolName, nil)
	if err != nil {
		t.Fatalf("BeginDelete SQL pool: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll SQL pool delete: %v", err)
	}
}

// TestSDKSQLPoolPartialUpdate drives the real armsynapse SQLPoolsClient.BeginUpdate
// (PATCH, SqlPoolPatchInfo) and asserts ARM partial-update semantics: a patch that
// carries only tags must leave the SKU, collation and maxSizeBytes untouched, and a
// patch of a pool that does not exist must be a 404, never an implicit create.
func TestSDKSQLPoolPartialUpdate(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	const poolName = "dwpool"

	wsClient, err := armsynapse.NewWorkspacesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewWorkspacesClient: %v", err)
	}

	createWorkspace(t, ctx, wsClient)

	c, err := armsynapse.NewSQLPoolsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewSQLPoolsClient: %v", err)
	}

	createPoller, err := c.BeginCreate(ctx, rgName, wsName, poolName, armsynapse.SQLPool{
		Location: to.Ptr("eastus"),
		SKU:      &armsynapse.SKU{Name: to.Ptr("DW100c"), Tier: to.Ptr("DataWarehouse")},
		Properties: &armsynapse.SQLPoolResourceProperties{
			Collation:    to.Ptr("SQL_Latin1_General_CP1_CI_AS"),
			MaxSizeBytes: to.Ptr[int64](263882790666240),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate SQL pool: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll SQL pool create: %v", err)
	}

	// PATCH with tags only: the SKU/collation/maxSizeBytes must survive.
	updPoller, err := c.BeginUpdate(ctx, rgName, wsName, poolName, armsynapse.SQLPoolPatchInfo{
		Tags: map[string]*string{"env": to.Ptr("prod")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate SQL pool: %v", err)
	}

	if _, err := updPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll SQL pool update: %v", err)
	}

	got, err := c.Get(ctx, rgName, wsName, poolName, nil)
	if err != nil {
		t.Fatalf("Get SQL pool: %v", err)
	}

	if got.SKU == nil || got.SKU.Name == nil || *got.SKU.Name != "DW100c" {
		t.Fatalf("partial patch clobbered SKU: got %v, want DW100c preserved", got.SKU)
	}

	if got.Properties == nil || got.Properties.Collation == nil ||
		*got.Properties.Collation != "SQL_Latin1_General_CP1_CI_AS" {
		t.Fatalf("partial patch clobbered collation: got %v", got.Properties)
	}

	if got.Properties.MaxSizeBytes == nil || *got.Properties.MaxSizeBytes != 263882790666240 {
		t.Fatalf("partial patch clobbered maxSizeBytes: got %v", got.Properties)
	}

	if got.Tags["env"] == nil || *got.Tags["env"] != "prod" {
		t.Fatalf("patch tags = %v, want env=prod", got.Tags)
	}

	// PATCH of a non-existent pool must be a 404, not an implicit create.
	if _, err := c.BeginUpdate(ctx, rgName, wsName, "ghostpool", armsynapse.SQLPoolPatchInfo{
		Tags: map[string]*string{"a": to.Ptr("b")},
	}, nil); err == nil {
		t.Fatal("BeginUpdate of a non-existent SQL pool returned nil error, want 404")
	}
}

func pausePool(t *testing.T, ctx context.Context, c *armsynapse.SQLPoolsClient, name string) *string {
	t.Helper()

	poller, err := c.BeginPause(ctx, rgName, wsName, name, nil)
	if err != nil {
		t.Fatalf("BeginPause SQL pool: %v", err)
	}

	res, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("poll SQL pool pause: %v", err)
	}

	if res.Properties == nil {
		return nil
	}

	return res.Properties.Status
}

func resumePool(t *testing.T, ctx context.Context, c *armsynapse.SQLPoolsClient, name string) *string {
	t.Helper()

	poller, err := c.BeginResume(ctx, rgName, wsName, name, nil)
	if err != nil {
		t.Fatalf("BeginResume SQL pool: %v", err)
	}

	res, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("poll SQL pool resume: %v", err)
	}

	if res.Properties == nil {
		return nil
	}

	return res.Properties.Status
}

func assertSQLStatus(t *testing.T, action string, got *string, want string) {
	t.Helper()

	if got == nil || *got != want {
		t.Fatalf("SQL pool status after %s = %v, want %s", action, got, want)
	}
}

func sqlPoolNames(items []*armsynapse.SQLPool) []string {
	names := make([]string, 0, len(items))
	for _, p := range items {
		names = append(names, *p.Name)
	}

	return names
}

func bigDataLifecycle(t *testing.T, ctx context.Context, ts *httptest.Server) {
	t.Helper()

	const poolName = "sparkpool"

	c, err := armsynapse.NewBigDataPoolsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewBigDataPoolsClient: %v", err)
	}

	poller, err := c.BeginCreateOrUpdate(ctx, rgName, wsName, poolName, armsynapse.BigDataPoolResourceInfo{
		Location: to.Ptr("eastus"),
		Properties: &armsynapse.BigDataPoolResourceProperties{
			NodeCount:      to.Ptr[int32](3),
			NodeSize:       to.Ptr(armsynapse.NodeSizeSmall),
			NodeSizeFamily: to.Ptr(armsynapse.NodeSizeFamilyMemoryOptimized),
			SparkVersion:   to.Ptr("3.3"),
			AutoScale: &armsynapse.AutoScaleProperties{
				Enabled:      to.Ptr(true),
				MinNodeCount: to.Ptr[int32](3),
				MaxNodeCount: to.Ptr[int32](10),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate big data pool: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll big data pool create: %v", err)
	}

	got, err := c.Get(ctx, rgName, wsName, poolName, nil)
	if err != nil {
		t.Fatalf("Get big data pool: %v", err)
	}

	if got.Properties == nil || got.Properties.NodeCount == nil || *got.Properties.NodeCount != 3 {
		t.Fatalf("big data pool nodeCount = %v, want 3", got.Properties)
	}

	if got.Properties.AutoScale == nil || got.Properties.AutoScale.MaxNodeCount == nil ||
		*got.Properties.AutoScale.MaxNodeCount != 10 {
		t.Fatalf("big data pool autoScale = %v, want max 10", got.Properties)
	}

	pager := c.NewListByWorkspacePager(rgName, wsName, nil)
	assertNames(t, "big data pools", drainPager(t, ctx, pager.More, pager.NextPage,
		func(p armsynapse.BigDataPoolsClientListByWorkspaceResponse) []string {
			return bigDataPoolNames(p.Value)
		}), poolName)
}

func bigDataPoolNames(items []*armsynapse.BigDataPoolResourceInfo) []string {
	names := make([]string, 0, len(items))
	for _, p := range items {
		names = append(names, *p.Name)
	}

	return names
}

func intRuntimeLifecycle(t *testing.T, ctx context.Context, ts *httptest.Server) {
	t.Helper()

	const irName = "autoResolveIntegrationRuntime"

	c, err := armsynapse.NewIntegrationRuntimesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewIntegrationRuntimesClient: %v", err)
	}

	createPoller, err := c.BeginCreate(ctx, rgName, wsName, irName, armsynapse.IntegrationRuntimeResource{
		Properties: &armsynapse.ManagedIntegrationRuntime{
			Type:        to.Ptr(armsynapse.IntegrationRuntimeTypeManaged),
			Description: to.Ptr("managed IR"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate integration runtime: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll integration runtime create: %v", err)
	}

	got, err := c.Get(ctx, rgName, wsName, irName, nil)
	if err != nil {
		t.Fatalf("Get integration runtime: %v", err)
	}

	if got.Name == nil || *got.Name != irName {
		t.Fatalf("integration runtime name = %v, want %s", got.Name, irName)
	}

	if _, ok := got.Properties.(*armsynapse.ManagedIntegrationRuntime); !ok {
		t.Fatalf("integration runtime properties type = %T, want *ManagedIntegrationRuntime", got.Properties)
	}

	startIntRuntime(t, ctx, c, irName)
	stopIntRuntime(t, ctx, c, irName)

	pager := c.NewListByWorkspacePager(rgName, wsName, nil)
	assertNames(t, "integration runtimes", drainPager(t, ctx, pager.More, pager.NextPage,
		func(p armsynapse.IntegrationRuntimesClientListByWorkspaceResponse) []string {
			return intRuntimeNames(p.Value)
		}), irName)

	delPoller, err := c.BeginDelete(ctx, rgName, wsName, irName, nil)
	if err != nil {
		t.Fatalf("BeginDelete integration runtime: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll integration runtime delete: %v", err)
	}
}

func startIntRuntime(t *testing.T, ctx context.Context, c *armsynapse.IntegrationRuntimesClient, name string) {
	t.Helper()

	poller, err := c.BeginStart(ctx, rgName, wsName, name, nil)
	if err != nil {
		t.Fatalf("BeginStart integration runtime: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll integration runtime start: %v", err)
	}
}

func stopIntRuntime(t *testing.T, ctx context.Context, c *armsynapse.IntegrationRuntimesClient, name string) {
	t.Helper()

	poller, err := c.BeginStop(ctx, rgName, wsName, name, nil)
	if err != nil {
		t.Fatalf("BeginStop integration runtime: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("poll integration runtime stop: %v", err)
	}
}

func intRuntimeNames(items []*armsynapse.IntegrationRuntimeResource) []string {
	names := make([]string, 0, len(items))
	for _, ir := range items {
		names = append(names, *ir.Name)
	}

	return names
}

func TestSDKListOperations(t *testing.T) {
	ctx := context.Background()
	ts := newServer(t)

	client, err := armsynapse.NewOperationsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewOperationsClient: %v", err)
	}

	// Real armsynapse.OperationsClient.List omits api-version and expects a bare JSON array.
	resp, err := client.List(ctx, nil)
	if err != nil {
		t.Fatalf("OperationsClient.List: %v", err)
	}

	if len(resp.AvailableRpOperationArray) == 0 {
		t.Fatal("expected non-empty AvailableRpOperationArray")
	}

	seen := make(map[string]bool, len(resp.AvailableRpOperationArray))
	for i, op := range resp.AvailableRpOperationArray {
		if op == nil || op.Name == nil || !strings.HasPrefix(*op.Name, "Microsoft.Synapse/") {
			t.Fatalf("op[%d] invalid: %+v", i, op)
		}

		if op.Display == nil || op.Display.Provider == nil || *op.Display.Provider != "Microsoft.Synapse" ||
			op.Display.Resource == nil || *op.Display.Resource == "" ||
			op.Display.Operation == nil || *op.Display.Operation == "" {
			t.Errorf("op[%d] (%s) incomplete display: %+v", i, *op.Name, op.Display)
		}

		if op.IsDataAction == nil || *op.IsDataAction != "false" {
			t.Errorf("op[%d] (%s) isDataAction = %v, want \"false\"", i, *op.Name, op.IsDataAction)
		}

		seen[*op.Name] = true
	}

	for _, want := range []string{"Microsoft.Synapse/operations/read", "Microsoft.Synapse/workspaces/read"} {
		if !seen[want] {
			t.Errorf("operations catalog missing %q", want)
		}
	}

	reqVer, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/providers/Microsoft.Synapse/operations?api-version=2021-06-01", nil)
	if err != nil {
		t.Fatalf("new GET request: %v", err)
	}

	respVer, err := ts.Client().Do(reqVer)
	if err != nil {
		t.Fatalf("GET with api-version: %v", err)
	}
	defer respVer.Body.Close()

	if respVer.StatusCode != http.StatusOK {
		t.Errorf("GET with api-version status = %d, want 200", respVer.StatusCode)
	}

	reqPost, err := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.URL+"/providers/Microsoft.Synapse/operations?api-version=2021-06-01", nil)
	if err != nil {
		t.Fatalf("new POST request: %v", err)
	}

	respPost, err := ts.Client().Do(reqPost)
	if err != nil {
		t.Fatalf("POST operations: %v", err)
	}
	defer respPost.Body.Close()

	if respPost.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST operations status = %d, want 405", respPost.StatusCode)
	}

	reqMixed, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/Providers/microsoft.synapse/OPERATIONS", nil)
	if err != nil {
		t.Fatalf("new mixed-case GET request: %v", err)
	}

	respMixed, err := ts.Client().Do(reqMixed)
	if err != nil {
		t.Fatalf("mixed-case GET operations: %v", err)
	}
	defer respMixed.Body.Close()

	if respMixed.StatusCode != http.StatusOK {
		t.Errorf("mixed-case GET operations status = %d, want 200", respMixed.StatusCode)
	}

	for _, tc := range []struct {
		name   string
		method string
		path   string
		code   string
	}{
		{"invalid api-version", http.MethodGet, "/providers/Microsoft.Synapse/operations?api-version=latest", "InvalidApiVersionParameter"},
		{"POST missing api-version", http.MethodPost, "/providers/Microsoft.Synapse/operations", "MissingApiVersionParameter"},
		{"subscription-scoped missing api-version", http.MethodGet,
			"/subscriptions/" + subID + "/providers/Microsoft.Synapse/operations", "MissingApiVersionParameter"},
		{"subpath missing api-version", http.MethodGet, "/providers/Microsoft.Synapse/operations/abc", "MissingApiVersionParameter"},
	} {
		req, err := http.NewRequestWithContext(ctx, tc.method, ts.URL+tc.path, nil)
		if err != nil {
			t.Fatalf("%s: new request: %v", tc.name, err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("%s: do request: %v", tc.name, err)
		}

		rawBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if readErr != nil {
			t.Fatalf("%s: read body: %v", tc.name, readErr)
		}

		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(rawBody), tc.code) {
			t.Errorf("%s: status=%d body=%s, want 400 %s", tc.name, resp.StatusCode, rawBody, tc.code)
		}
	}
}
