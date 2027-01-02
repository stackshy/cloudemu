package insights

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	sub = "sub-1"
	rg  = "rg-1"
	ws  = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.OperationalInsights/workspaces/ws1"
)

func res(typ, name string, props map[string]any) *driver.Resource {
	return &driver.Resource{Subscription: sub, ResourceGroup: rg, Type: typ, Name: name, Location: "eastus", Properties: props}
}

func ref(typ, name string) driver.ResourceRef {
	return driver.ResourceRef{Subscription: sub, ResourceGroup: rg, Type: typ, Name: name}
}

// newWithActionGroup returns a store that holds the action group ag.
func newWithActionGroup(t *testing.T, opts *config.Options) (*Mock, driver.ResourceRef) {
	t.Helper()

	m := New(opts)
	if _, _, err := m.CreateOrUpdateResource(
		t.Context(), res(driver.TypeActionGroups, "ag", map[string]any{"groupShortName": "ag"}), "",
	); err != nil {
		t.Fatal(err)
	}

	return m, ref(driver.TypeActionGroups, "ag")
}

func wantBadRequest(t *testing.T, err error, code, contains string) {
	t.Helper()

	if err == nil {
		t.Fatalf("want error containing %q, got nil", contains)
	}

	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("error %v is not InvalidArgument", err)
	}

	if got := cerrors.ReasonOf(err); got != code {
		t.Fatalf("reason = %q, want %q (%v)", got, code, err)
	}

	if !strings.Contains(err.Error(), contains) {
		t.Fatalf("error %q does not contain %q", err, contains)
	}
}

func TestValidationRejects(t *testing.T) {
	capacity := func(minimum, maximum, def string) map[string]any {
		return map[string]any{"profiles": []any{map[string]any{
			"name": "p", "capacity": map[string]any{"minimum": minimum, "maximum": maximum, "default": def},
		}}}
	}

	cases := []struct {
		name     string
		res      *driver.Resource
		code     string
		contains string
	}{
		{"short name too long", res(driver.TypeActionGroups, "ag", map[string]any{"groupShortName": "thirteenchars"}), driver.ReasonInvalidDefinition, "too long"},
		{"short name missing", res(driver.TypeActionGroups, "ag", map[string]any{}), driver.ReasonInvalidDefinition, "required"},
		{"severity", res(driver.TypeMetricAlerts, "ma", map[string]any{"severity": float64(5)}), driver.ReasonInvalidDefinition, "Severity"},
		{"frequency", res(driver.TypeMetricAlerts, "ma", map[string]any{"evaluationFrequency": "PT2M"}), driver.ReasonInvalidDefinition, "Evaluation frequency"},
		{"window", res(driver.TypeMetricAlerts, "ma", map[string]any{"windowSize": "PT2H"}), driver.ReasonInvalidDefinition, "Window size"},
		{
			"window shorter than frequency",
			res(driver.TypeMetricAlerts, "ma", map[string]any{"evaluationFrequency": "PT15M", "windowSize": "PT5M"}),
			driver.ReasonInvalidDefinition, "greater than or equal",
		},
		{"no profiles", res(driver.TypeAutoscaleSettings, "as", map[string]any{}), driver.ReasonInvalidDefinition, "at least one profile"},
		{"min above max", res(driver.TypeAutoscaleSettings, "as", capacity("3", "2", "2")), driver.ReasonInvalidDefinition, "capacity is not valid"},
		{"default above max", res(driver.TypeAutoscaleSettings, "as", capacity("1", "2", "5")), driver.ReasonInvalidDefinition, "capacity is not valid"},
		{"sqr no scopes", res(driver.TypeScheduledQueryRules, "q", map[string]any{}), driver.ReasonInvalidDefinition, "scope"},
		{
			"sqr no criteria",
			res(driver.TypeScheduledQueryRules, "q", map[string]any{"scopes": []any{ws}}),
			driver.ReasonInvalidDefinition, "criteria",
		},
		{
			"dcr undeclared destination",
			res(driver.TypeDataCollectionRules, "d", map[string]any{
				"destinations": map[string]any{"logAnalytics": []any{map[string]any{"name": "la"}}},
				"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-Syslog"}, "destinations": []any{"other"}}},
			}),
			driver.ReasonInvalidDataFlow, "'other'",
		},
		{"webtest no locations", res(driver.TypeWebTests, "w", map[string]any{"SyntheticMonitorId": "w", "Name": "w", "Kind": "ping"}), driver.ReasonInvalidDefinition, "location"},
		{
			"webtest frequency",
			res(driver.TypeWebTests, "w", map[string]any{
				"SyntheticMonitorId": "w", "Name": "w", "Kind": "standard", "Locations": []any{map[string]any{"Id": "x"}}, "Frequency": float64(60),
			}),
			driver.ReasonInvalidDefinition, "frequency",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := New(config.NewOptions()).CreateOrUpdateResource(t.Context(), tc.res, "2023-01-01")
			wantBadRequest(t, err, tc.code, tc.contains)
		})
	}
}

func TestSolutionRequiresPlanAndWorkspace(t *testing.T) {
	m := New(config.NewOptions())

	r := res(driver.TypeSolutions, "ContainerInsights(ws1)", map[string]any{"workspaceResourceId": ws})
	if _, _, err := m.CreateOrUpdateResource(t.Context(), r, ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put without plan = %v, want InvalidArgument", err)
	}

	r.Extra = map[string]any{"plan": map[string]any{"name": "ContainerInsights(ws1)", "publisher": "Microsoft", "product": "OMSGallery/ContainerInsights"}}

	stored, created, err := m.CreateOrUpdateResource(t.Context(), r, "")
	if err != nil || !created || stored.Properties["provisioningState"] != "Succeeded" {
		t.Fatalf("Put = %v created=%v props=%v", err, created, stored.Properties)
	}
}

func TestComputedFieldsFixedAtCreate(t *testing.T) {
	m := New(config.NewOptions())
	props := func() map[string]any {
		return map[string]any{
			"destinations": map[string]any{"azureMonitorMetrics": map[string]any{"name": "m"}},
			"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-InsightsMetrics"}, "destinations": []any{"m"}}},
		}
	}

	first, created, err := m.CreateOrUpdateResource(t.Context(), res(driver.TypeDataCollectionRules, "dcr", props()), "2023-03-11")
	if err != nil || !created {
		t.Fatalf("create: %v %v", err, created)
	}

	id, _ := first.Properties["immutableId"].(string)
	if !strings.HasPrefix(id, "dcr-") || len(id) != len("dcr-")+immutableIDHexLen {
		t.Fatalf("immutableId = %q", id)
	}

	second, created, err := m.CreateOrUpdateResource(t.Context(), res(driver.TypeDataCollectionRules, "dcr", props()), "2023-03-11")
	if err != nil || created || second.Properties["immutableId"] != id {
		t.Fatalf("update: err=%v created=%v id=%v want %s", err, created, second.Properties["immutableId"], id)
	}

	sqr := func() *driver.Resource {
		return res(driver.TypeScheduledQueryRules, "q", map[string]any{
			"scopes": []any{ws}, "criteria": map[string]any{"allOf": []any{map[string]any{"query": "Heartbeat"}}},
		})
	}

	if _, _, err := m.CreateOrUpdateResource(t.Context(), sqr(), "2023-03-15-preview"); err != nil {
		t.Fatal(err)
	}

	got, _, err := m.CreateOrUpdateResource(t.Context(), sqr(), "2024-01-01-preview")
	if err != nil || got.Properties["createdWithApiVersion"] != "2023-03-15-preview" || got.Extra["kind"] != "LogAlert" {
		t.Fatalf("update: %v props=%v extra=%v", err, got.Properties, got.Extra)
	}
}

func TestMetricAlertDefaults(t *testing.T) {
	got, _, err := New(config.NewOptions()).CreateOrUpdateResource(t.Context(), res(driver.TypeMetricAlerts, "ma", map[string]any{"severity": float64(3)}), "")
	if err != nil || got.Properties["autoMitigate"] != true || got.Properties["provisioningState"] != "Succeeded" {
		t.Fatalf("Put = %v %v", err, got.Properties)
	}
}

func TestListAndPurge(t *testing.T) {
	m := New(config.NewOptions())

	for _, r := range []*driver.Resource{
		res(driver.TypeActionGroups, "b", map[string]any{"groupShortName": "b"}),
		res(driver.TypeActionGroups, "a", map[string]any{"groupShortName": "a"}),
		{Subscription: sub, ResourceGroup: "other", Type: driver.TypeActionGroups, Name: "c", Properties: map[string]any{"groupShortName": "c"}},
	} {
		if _, _, err := m.CreateOrUpdateResource(t.Context(), r, ""); err != nil {
			t.Fatal(err)
		}
	}

	if got, _ := m.ListResources(t.Context(), sub, rg, driver.TypeActionGroups); len(got) != 2 || got[0].Name != "a" {
		t.Fatalf("List rg = %v", got)
	}

	if got, _ := m.ListResources(t.Context(), sub, "", driver.TypeActionGroups); len(got) != 3 {
		t.Fatalf("List sub = %d, want 3", len(got))
	}

	if err := m.Purge(t.Context(), scope.Scope{Subscription: sub, ResourceGroup: "RG-1"}); err != nil {
		t.Fatal(err)
	}

	if got, _ := m.ListResources(t.Context(), sub, "", driver.TypeActionGroups); len(got) != 1 {
		t.Fatalf("%d action groups after the purge, want 1", len(got))
	}

	other := driver.ResourceRef{Subscription: sub, ResourceGroup: "other", Type: driver.TypeActionGroups, Name: "C"}
	if _, err := m.GetResource(t.Context(), other); err != nil {
		t.Fatal("other group's action group was purged or lookup is case-sensitive")
	}
}

func TestDiagnosticSettingRules(t *testing.T) {
	m := New(config.NewOptions())
	sa := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa1"
	logs := func(entries ...map[string]any) []any {
		out := make([]any, 0, len(entries))
		for _, e := range entries {
			out = append(out, e)
		}

		return out
	}

	if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "none", map[string]any{}); err == nil {
		t.Fatal("setting with no destination accepted")
	}

	_, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "bad", map[string]any{"workspaceId": ws, "logs": logs(map[string]any{"category": "Nope", "enabled": true})})
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "Category 'Nope'")

	ds, created, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), strings.TrimPrefix(ws, "/"), "ds1", map[string]any{
		"workspaceId": ws, "logs": logs(map[string]any{"categoryGroup": "allLogs", "enabled": true}),
	})
	if err != nil || !created || ds.ResourceURI != ws {
		t.Fatalf("Put ds1 = %v created=%v uri=%q", err, created, ds.ResourceURI)
	}

	_, _, err = m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "ds2", map[string]any{
		"workspaceId": strings.ToUpper(ws), "logs": logs(map[string]any{"category": "Audit", "enabled": true}),
	})
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "is already used in diagnostic setting 'ds1' for category 'Audit'")

	// A different sink for the same category is fine.
	if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "ds2", map[string]any{
		"storageAccountId": sa, "logs": logs(map[string]any{"category": "Audit", "enabled": true}),
	}); err != nil {
		t.Fatalf("other sink rejected: %v", err)
	}

	for i := 3; i <= maxDiagnosticSettings; i++ {
		name := "ds" + string(rune('0'+i))
		if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, name, map[string]any{"marketplacePartnerId": "p" + name}); err != nil {
			t.Fatalf("Put %s: %v", name, err)
		}
	}

	_, _, err = m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "ds6", map[string]any{"marketplacePartnerId": "p6"})
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "maximum")

	// Updating an existing setting is not a sixth one.
	if _, created, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "DS5", map[string]any{"marketplacePartnerId": "p5b"}); err != nil || created {
		t.Fatalf("update ds5 = %v created=%v", err, created)
	}
}

func TestDiagnosticSettingsMoveAndPurge(t *testing.T) {
	m := New(config.NewOptions())
	vm := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1"

	if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), vm, "d", map[string]any{"workspaceId": ws}); err != nil {
		t.Fatal(err)
	}

	m.MoveDiagnostics(scope.Move{ResourceID: vm, OldRoot: "/subscriptions/sub-1/resourceGroups/rg-1", NewRoot: "/subscriptions/sub-1/resourceGroups/rg-2"})

	moved := strings.Replace(vm, "rg-1", "rg-2", 1)
	if _, err := m.GetDiagnosticSetting(t.Context(), moved, "d"); err != nil {
		t.Fatal("setting did not move")
	}

	if err := m.Purge(t.Context(), scope.Scope{Subscription: sub, ResourceGroup: "rg-2"}); err != nil {
		t.Fatal(err)
	}

	if got, _ := m.ListDiagnosticSettings(t.Context(), moved); len(got) != 0 {
		t.Fatalf("settings after purge = %d", len(got))
	}
}

func TestCategories(t *testing.T) {
	cats, known := categories(ws)
	if !known || !findCategory(cats, "Audit", driver.CategoryLogs) || !findCategory(cats, "AllMetrics", driver.CategoryMetrics) {
		t.Fatalf("workspace categories = %+v", cats)
	}

	if audit := expandGroup(cats, groupAudit); len(audit) != 1 || audit[0] != "Audit" {
		t.Fatalf("audit group = %v", audit)
	}

	blob := "/subscriptions/s/resourceGroups/r/providers/Microsoft.Storage/storageAccounts/sa/blobServices/default"
	if cats, known := categories(blob); !known || !findCategory(cats, "StorageWrite", driver.CategoryLogs) {
		t.Fatalf("blob categories = %+v", cats)
	}

	if cats, known := categories("/subscriptions/s/resourceGroups/r/providers/Contoso.X/things/t"); known || len(cats) != 1 {
		t.Fatalf("unknown type categories = %+v known=%v", cats, known)
	}
}

func TestTestNotifications(t *testing.T) {
	m, ag := newWithActionGroup(t, config.NewOptions())

	if _, err := m.CreateTestNotification(t.Context(), ag, map[string]any{"emailReceivers": []any{map[string]any{"name": "e"}}}); err == nil {
		t.Fatal("missing alertType accepted")
	}

	if _, err := m.CreateTestNotification(t.Context(), ag, map[string]any{"alertType": "budget"}); err == nil {
		t.Fatal("no receivers accepted")
	}

	n, err := m.CreateTestNotification(t.Context(), ag, map[string]any{
		"alertType":        "budget",
		"emailReceivers":   []any{map[string]any{"name": "e"}},
		"webhookReceivers": []any{map[string]any{"name": "w"}},
	})
	if err != nil || n.State != "Complete" || len(n.Details) != 2 || n.Details[0].MechanismType != "Email" {
		t.Fatalf("notification = %+v %v", n, err)
	}

	if got, err := m.GetTestNotification(t.Context(), ag, n.ID); err != nil || got.ActionGroupID != actionGroupID(ag) {
		t.Fatalf("lookup = %+v %v", got, err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src, ag := newWithActionGroup(t, config.NewOptions())

	if _, _, err := src.CreateOrUpdateDiagnosticSetting(t.Context(), ws, "d", map[string]any{"workspaceId": ws}); err != nil {
		t.Fatal(err)
	}

	n, err := src.CreateTestNotification(ctx, ag, map[string]any{"alertType": "x", "smsReceivers": []any{map[string]any{"name": "s"}}})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions())
	if err := dst.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	if _, err := dst.GetResource(ctx, ag); err != nil {
		t.Error("action group lost")
	}

	if _, err := dst.GetDiagnosticSetting(ctx, ws, "d"); err != nil {
		t.Error("diagnostic setting lost")
	}

	if _, err := dst.GetTestNotification(ctx, ag, n.ID); err != nil {
		t.Error("test notification lost")
	}

	again, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	if err != nil || string(again.State) != string(snap.State) {
		t.Errorf("snapshot after restore differs: %v", err)
	}
}

func TestParseDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"PT1M": time.Minute, "PT5M": 5 * time.Minute, "PT1H30M": 90 * time.Minute, "P1D": 24 * time.Hour,
		"PT30S": 30 * time.Second, "P1DT6H": 30 * time.Hour, "pt15m": 15 * time.Minute,
	}

	for in, want := range cases {
		if got, ok := driver.ParseDuration(in); !ok || got != want {
			t.Errorf("ParseDuration(%q) = %v %v, want %v", in, got, ok, want)
		}
	}

	for _, bad := range []string{"", "5M", "PT", "PTXM", "P", "PT5Q"} {
		if _, ok := driver.ParseDuration(bad); ok {
			t.Errorf("ParseDuration(%q) ok, want false", bad)
		}
	}
}

// TestPurgeTree deletes the diagnostic settings of a deleted resource, and
// keeps those of a sibling that only shares a name prefix.
func TestPurgeTree(t *testing.T) {
	const vm = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1"

	m := New(config.NewOptions())

	for _, id := range []string{vm, vm + "0"} {
		if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), id, "d", map[string]any{"workspaceId": ws}); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.PurgeTree(t.Context(), strings.ToUpper(vm)); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]int{vm: 0, vm + "0": 1} {
		if got, err := m.ListDiagnosticSettings(t.Context(), id); err != nil || len(got) != want {
			t.Errorf("settings of %s = %v, %v, want %d", id, got, err, want)
		}
	}
}

func TestDiagnosticSettingsCategory(t *testing.T) {
	const vault = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.KeyVault/vaults/v"

	m := New(config.NewOptions())

	if cat, err := m.GetDiagnosticSettingsCategory(t.Context(), vault, "allmetrics"); err != nil || cat.Name != allMetrics {
		t.Errorf("category = %v %v, want AllMetrics", cat, err)
	}

	_, err := m.GetDiagnosticSettingsCategory(t.Context(), vault, "Nope")
	if !cerrors.IsNotFound(err) || cerrors.Message(err) != "The diagnostic settings category 'Nope' doesn't exist." {
		t.Errorf("missing category: err = %v, want NotFound", err)
	}
}

func TestResourceWithoutLocationIsGlobal(t *testing.T) {
	m := New(config.NewOptions())

	group := res(driver.TypeActionGroups, "ag", map[string]any{"groupShortName": "ag"})
	group.Location = ""

	if stored, _, err := m.CreateOrUpdateResource(t.Context(), group, ""); err != nil || stored.Location != "global" {
		t.Errorf("stored = %+v %v, want location global", stored, err)
	}

	seg := snapshot.Segment{State: []byte(`{"resources":{"k":{"Name":"old"}}}`)}
	if err := m.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	if old, _ := m.resources.Get("k"); old.Location != "global" || old.Properties == nil {
		t.Errorf("restored = %+v, want location and properties filled", old)
	}
}

func TestScheduledQueryRuleLocation(t *testing.T) {
	m := New(config.NewOptions())
	rule := func(location string) *driver.Resource {
		r := res(driver.TypeScheduledQueryRules, "q1", map[string]any{
			"scopes":   []any{ws},
			"criteria": map[string]any{"allOf": []any{map[string]any{"query": "Heartbeat"}}},
		})
		r.Location = location

		return r
	}

	// Missing or blank location must be rejected with LocationRequired on create.
	for _, loc := range []string{"", "   "} {
		_, _, err := m.CreateOrUpdateResource(t.Context(), rule(loc), "2023-03-15-preview")
		wantBadRequest(t, err, "LocationRequired", "location")
	}

	// Valid create keeps the requested location.
	created, isNew, err := m.CreateOrUpdateResource(t.Context(), rule("eastus"), "2023-03-15-preview")
	if err != nil || !isNew || created.Location != "eastus" {
		t.Fatalf("create = %+v created=%v err=%v, want eastus", created, isNew, err)
	}

	// Updating with the same region (case/space-insensitive) succeeds.
	same, isNew, err := m.CreateOrUpdateResource(t.Context(), rule("East US"), "2023-03-15-preview")
	if err != nil || isNew || same.Location != "East US" {
		t.Fatalf("update same region = %+v created=%v err=%v", same, isNew, err)
	}

	// Updating with missing location is rejected.
	_, _, err = m.CreateOrUpdateResource(t.Context(), rule(""), "2023-03-15-preview")
	wantBadRequest(t, err, "LocationRequired", "location")

	// Moving to another region via PUT is rejected with InvalidResourceLocation.
	_, _, err = m.CreateOrUpdateResource(t.Context(), rule("westus"), "2023-03-15-preview")
	if err == nil || !cerrors.IsFailedPrecondition(err) || cerrors.ReasonOf(err) != "InvalidResourceLocation" {
		t.Fatalf("PUT move location err = %v, want FailedPrecondition/InvalidResourceLocation", err)
	}

	// Stored location must remain unchanged after rejected move.
	got, err := m.GetResource(t.Context(), ref(driver.TypeScheduledQueryRules, "q1"))
	if err != nil || got.Location != "East US" {
		t.Fatalf("stored after rejected PUT = %+v err=%v, want East US", got, err)
	}

	// Moving via PATCH is also rejected with InvalidResourceLocation.
	_, err = m.UpdateResource(t.Context(), ref(driver.TypeScheduledQueryRules, "q1"),
		&driver.ResourceUpdate{Location: "westus"}, "2023-03-15-preview")
	if err == nil || !cerrors.IsFailedPrecondition(err) || cerrors.ReasonOf(err) != "InvalidResourceLocation" {
		t.Fatalf("PATCH move location err = %v, want FailedPrecondition/InvalidResourceLocation", err)
	}

	// PATCH without location preserves the existing location.
	patched, err := m.UpdateResource(t.Context(), ref(driver.TypeScheduledQueryRules, "q1"),
		&driver.ResourceUpdate{Properties: map[string]any{"description": "updated"}}, "2023-03-15-preview")
	if err != nil || patched.Location != "East US" {
		t.Fatalf("PATCH without location = %+v err=%v, want East US", patched, err)
	}

	// Restore of a legacy scheduled query rule snapshot without location leaves it empty.
	seg := snapshot.Segment{State: []byte(`{"resources":{"legacy":{"Type":"scheduledQueryRules","Name":"old"}}}`)}
	if err := m.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	if old, _ := m.resources.Get("legacy"); old.Location != "" || old.Properties == nil {
		t.Errorf("restored scheduledQueryRule = %+v, want empty location and non-nil properties", old)
	}
}
