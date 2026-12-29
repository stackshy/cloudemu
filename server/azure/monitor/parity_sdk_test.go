package monitor_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	parityRG = "/subscriptions/sub-1/resourceGroups/rg-1"
	parityWS = parityRG + "/providers/Microsoft.OperationalInsights/workspaces/wsmon1"
)

// newFullServer runs the whole Azure server (every handler, the ARM router)
// over a fresh provider, with rg-1 and a Log Analytics workspace in place.
func newFullServer(t *testing.T) *httptest.Server {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	if code, body := doJSON(t, ts, http.MethodPut, parityWS+"?api-version=2022-10-01",
		`{"location":"westus2","properties":{"retentionInDays":30}}`); code != http.StatusCreated {
		t.Fatalf("PUT workspace = %d %v", code, body)
	}

	return ts
}

func wantARMError(t *testing.T, err error, status int, code string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("error %v is not a ResponseError", err)
	}

	if re.StatusCode != status || re.ErrorCode != code {
		t.Fatalf("error = %d %s, want %d %s", re.StatusCode, re.ErrorCode, status, code)
	}
}

func sqrResource(scopes ...string) armmonitor.ScheduledQueryRuleResource {
	return armmonitor.ScheduledQueryRuleResource{
		Location: to.Ptr("westus2"),
		Kind:     to.Ptr(armmonitor.KindLogAlert),
		Properties: &armmonitor.ScheduledQueryRuleProperties{
			Scopes:              to.SliceOfPtrs(scopes...),
			Severity:            to.Ptr(armmonitor.AlertSeverityThree),
			EvaluationFrequency: to.Ptr("PT5M"),
			WindowSize:          to.Ptr("PT10M"),
			Criteria: &armmonitor.ScheduledQueryRuleCriteria{AllOf: []*armmonitor.Condition{{
				Query:           to.Ptr("Heartbeat"),
				TimeAggregation: to.Ptr(armmonitor.TimeAggregationCount),
				Operator:        to.Ptr(armmonitor.ConditionOperatorGreaterThan),
				Threshold:       to.Ptr(0.0),
			}}},
		},
	}
}

func TestSDKScheduledQueryRuleLifecycle(t *testing.T) {
	ts := newFullServer(t)
	ctx := context.Background()

	c, err := armmonitor.NewScheduledQueryRulesClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.CreateOrUpdate(ctx, "rg-1", "sq1", sqrResource(), nil)
	wantARMError(t, err, http.StatusBadRequest, "BadRequest")

	created, err := c.CreateOrUpdate(ctx, "rg-1", "sq1", sqrResource(parityWS), nil)
	if err != nil {
		t.Fatal(err)
	}

	p := created.Properties
	if deref(p.CreatedWithAPIVersion) == "" || p.IsLegacyLogAnalyticsRule == nil || *p.IsLegacyLogAnalyticsRule ||
		created.Kind == nil || *created.Kind != armmonitor.KindLogAlert {
		t.Fatalf("computed fields = %+v kind=%v", p, created.Kind)
	}

	upd, err := c.Update(ctx, "rg-1", "sq1", armmonitor.ScheduledQueryRuleResourcePatch{
		Properties: &armmonitor.ScheduledQueryRuleProperties{Severity: to.Ptr(armmonitor.AlertSeverityOne)},
	}, nil)
	if err != nil || *upd.Properties.Severity != armmonitor.AlertSeverityOne || len(upd.Properties.Scopes) != 1 {
		t.Fatalf("Update = %v %+v", err, upd.Properties)
	}

	pager := c.NewListByResourceGroupPager("rg-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 1 || deref(page.Value[0].Name) != "sq1" {
		t.Fatalf("list = %v %+v", err, page.Value)
	}

	if _, err := c.Delete(ctx, "rg-1", "sq1", nil); err != nil {
		t.Fatal(err)
	}

	_, err = c.Get(ctx, "rg-1", "sq1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

func dcrResource(dest string) armmonitor.DataCollectionRuleResource {
	return armmonitor.DataCollectionRuleResource{
		Location: to.Ptr("westus2"),
		Properties: &armmonitor.DataCollectionRuleResourceProperties{
			Destinations: &armmonitor.DataCollectionRuleDestinations{
				LogAnalytics: []*armmonitor.LogAnalyticsDestination{{Name: to.Ptr("la"), WorkspaceResourceID: to.Ptr(parityWS)}},
			},
			DataFlows: []*armmonitor.DataFlow{{
				Streams:      []*armmonitor.KnownDataFlowStreams{to.Ptr(armmonitor.KnownDataFlowStreamsMicrosoftSyslog)},
				Destinations: []*string{to.Ptr(dest)},
			}},
		},
	}
}

func TestSDKDataCollectionRuleLifecycle(t *testing.T) {
	ts := newFullServer(t)
	ctx := context.Background()

	c, err := armmonitor.NewDataCollectionRulesClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Create(ctx, "rg-1", "dcr1", dcrResource("nope"), nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidPayload")

	created, err := c.Create(ctx, "rg-1", "dcr1", dcrResource("la"), nil)
	if err != nil {
		t.Fatal(err)
	}

	id := deref(created.Properties.ImmutableID)
	if !strings.HasPrefix(id, "dcr-") || *created.Properties.ProvisioningState != armmonitor.KnownDataCollectionRuleProvisioningStateSucceeded {
		t.Fatalf("computed = %q %v", id, created.Properties.ProvisioningState)
	}

	again, err := c.Create(ctx, "rg-1", "dcr1", dcrResource("la"), nil)
	if err != nil || deref(again.Properties.ImmutableID) != id {
		t.Fatalf("immutableId changed on update: %v %v", err, again.Properties.ImmutableID)
	}

	upd, err := c.Update(ctx, "rg-1", "dcr1", armmonitor.ResourceForUpdate{Tags: map[string]*string{"env": to.Ptr("dev")}}, nil)
	if err != nil || deref(upd.Tags["env"]) != "dev" || len(upd.Properties.DataFlows) != 1 {
		t.Fatalf("Update = %v %+v", err, upd)
	}

	if _, err := c.Delete(ctx, "rg-1", "dcr1", nil); err != nil {
		t.Fatal(err)
	}
}

func TestSDKActionGroupShortNameAndTestNotifications(t *testing.T) {
	ts := newFullServer(t)
	ctx := context.Background()

	c, err := armmonitor.NewActionGroupsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	ag := func(short string) armmonitor.ActionGroupResource {
		return armmonitor.ActionGroupResource{
			Location: to.Ptr("global"),
			Properties: &armmonitor.ActionGroup{
				GroupShortName: to.Ptr(short), Enabled: to.Ptr(true),
				EmailReceivers: []*armmonitor.EmailReceiver{{Name: to.Ptr("admin"), EmailAddress: to.Ptr("a@example.com")}},
			},
		}
	}

	_, err = c.CreateOrUpdate(ctx, "rg-1", "ag1", ag("thirteenchars"), nil)
	wantARMError(t, err, http.StatusBadRequest, "BadRequest")

	if _, err := c.CreateOrUpdate(ctx, "rg-1", "ag1", ag("ag1"), nil); err != nil {
		t.Fatal(err)
	}

	body := armmonitor.NotificationRequestBody{
		AlertType:      to.Ptr("budget"),
		EmailReceivers: []*armmonitor.EmailReceiver{{Name: to.Ptr("admin"), EmailAddress: to.Ptr("a@example.com")}},
	}

	poller, err := c.BeginCreateNotificationsAtActionGroupResourceLevel(ctx, "rg-1", "ag1", body, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Second})
	if err != nil {
		t.Fatal(err)
	}

	if deref(res.State) != "Complete" || len(res.ActionDetails) != 1 || deref(res.ActionDetails[0].MechanismType) != "Email" {
		t.Fatalf("notification = %+v", res.TestNotificationDetailsResponse)
	}

	_, err = c.BeginCreateNotificationsAtActionGroupResourceLevel(ctx, "rg-1", "missing", body, nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKDiagnosticSettingsCategoriesAndRules(t *testing.T) {
	ts := newFullServer(t)
	ctx := context.Background()

	cats, err := armmonitor.NewDiagnosticSettingsCategoryClient(sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	page, err := cats.NewListPager(parityWS, nil).NextPage(ctx)
	if err != nil || len(page.Value) != 4 {
		t.Fatalf("categories = %v %d", err, len(page.Value))
	}

	audit, err := cats.Get(ctx, parityWS, "Audit", nil)
	if err != nil || *audit.Properties.CategoryType != armmonitor.CategoryTypeLogs || len(audit.Properties.CategoryGroups) != 2 {
		t.Fatalf("Get Audit = %v %+v", err, audit)
	}

	ds, err := armmonitor.NewDiagnosticSettingsClient(sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	setting := func(category string) armmonitor.DiagnosticSettingsResource {
		return armmonitor.DiagnosticSettingsResource{Properties: &armmonitor.DiagnosticSettings{
			WorkspaceID: to.Ptr(parityWS),
			Logs:        []*armmonitor.LogSettings{{Category: to.Ptr(category), Enabled: to.Ptr(true)}},
		}}
	}

	got, err := ds.CreateOrUpdate(ctx, parityWS, "ds1", setting("Audit"), nil)
	if err != nil || !strings.HasPrefix(deref(got.ID), "/subscriptions/") {
		t.Fatalf("CreateOrUpdate = %v id=%q", err, deref(got.ID))
	}

	_, err = ds.CreateOrUpdate(ctx, parityWS, "ds2", setting("Audit"), nil)
	wantARMError(t, err, http.StatusBadRequest, "BadRequest")

	_, err = ds.CreateOrUpdate(ctx, parityWS, "ds3", setting("NotACategory"), nil)
	wantARMError(t, err, http.StatusBadRequest, "BadRequest")

	_, err = ds.CreateOrUpdate(ctx, parityRG+"/providers/Microsoft.OperationalInsights/workspaces/ghost", "ds1", setting("Audit"), nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	missingDest := setting("SummaryLogs")
	missingDest.Properties.WorkspaceID = to.Ptr(parityRG + "/providers/Microsoft.OperationalInsights/workspaces/ghost")
	_, err = ds.CreateOrUpdate(ctx, parityWS, "ds4", missingDest, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")
}

func TestSDKMetricsRegionTimespanAndNamespaces(t *testing.T) {
	cloudP := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Monitor: cloudP.Monitor, Insights: cloudP.Insights, VirtualMachines: cloudP.VirtualMachines}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	vm := `{"location":"westus2","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},` +
		`"storageProfile":{"imageReference":{"publisher":"Canonical","offer":"UbuntuServer","sku":"22.04-LTS","version":"latest"}},` +
		`"osProfile":{"computerName":"vm1","adminUsername":"u"},"networkProfile":{"networkInterfaces":[` +
		`{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/n"}]}}}`
	if code, got := doJSON(t, ts, http.MethodPut, vmURI+vmAPIVer, vm); code != http.StatusCreated {
		t.Fatalf("PUT VM = %d %v", code, got)
	}

	ctx := context.Background()

	c, err := armmonitor.NewMetricsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	end := time.Now().UTC().Add(time.Minute)
	start := end.Add(-2 * time.Hour)

	res, err := c.List(ctx, vmURI, &armmonitor.MetricsClientListOptions{
		Metricnames: to.Ptr("Percentage CPU"),
		Timespan:    to.Ptr(start.Format(time.RFC3339) + "/" + end.Format(time.RFC3339)),
		Interval:    to.Ptr("PT1H"),
		Aggregation: to.Ptr("Average,Maximum"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if deref(res.Resourceregion) != "westus2" || deref(res.Interval) != "PT1H" || !strings.Contains(deref(res.Timespan), "/") {
		t.Fatalf("response = region %q interval %q timespan %q", deref(res.Resourceregion), deref(res.Interval), deref(res.Timespan))
	}

	data := res.Value[0].Timeseries[0].Data
	if len(data) == 0 || data[0].Average == nil || data[0].Maximum == nil {
		t.Fatalf("data = %+v", data)
	}

	_, err = c.List(ctx, vmURI, &armmonitor.MetricsClientListOptions{Metricnames: to.Ptr("Percentage CPU"), Interval: to.Ptr("PT7Q")})
	wantARMError(t, err, http.StatusBadRequest, "BadRequest")

	ns, err := armmonitor.NewMetricNamespacesClient(sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	page, err := ns.NewListPager(vmURI, nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 || deref(page.Value[0].Properties.MetricNamespaceName) != "Microsoft.Compute/virtualMachines" {
		t.Fatalf("namespaces = %v %+v", err, page.Value)
	}
}

func TestSDKRedisMetricDefinitionsFromCatalog(t *testing.T) {
	ts := newFullServer(t)

	c, err := armmonitor.NewMetricDefinitionsClient("sub-1", sdkconfig.AzureCredential(), armClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	page, err := c.NewListPager(parityRG+"/providers/Microsoft.Cache/redis/r1", nil).NextPage(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	found := false

	for _, d := range page.Value {
		if deref(d.Name.Value) == "connectedclients" && *d.Unit == armmonitor.MetricUnitCount {
			found = true
		}
	}

	if !found || len(page.Value) < 10 {
		t.Fatalf("redis definitions = %d, connectedclients found=%v", len(page.Value), found)
	}
}
