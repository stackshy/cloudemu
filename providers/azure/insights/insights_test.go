package insights

import (
	"context"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	sub = "sub-1"
	rg  = "rg-1"
	ws  = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.OperationalInsights/workspaces/ws1"
)

func res(typ, name string, props map[string]any) *Resource {
	return &Resource{Subscription: sub, ResourceGroup: rg, Type: typ, Name: name, Location: "eastus", Properties: props}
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
		res      *Resource
		code     string
		contains string
	}{
		{"short name too long", res(TypeActionGroups, "ag", map[string]any{"groupShortName": "thirteenchars"}), ReasonInvalidProperty, "too long"},
		{"short name missing", res(TypeActionGroups, "ag", map[string]any{}), ReasonInvalidProperty, "required"},
		{"severity", res(TypeMetricAlerts, "ma", map[string]any{"severity": float64(5)}), ReasonInvalidProperty, "Severity"},
		{"frequency", res(TypeMetricAlerts, "ma", map[string]any{"evaluationFrequency": "PT2M"}), ReasonInvalidProperty, "Evaluation frequency"},
		{"window", res(TypeMetricAlerts, "ma", map[string]any{"windowSize": "PT2H"}), ReasonInvalidProperty, "Window size"},
		{
			"window shorter than frequency",
			res(TypeMetricAlerts, "ma", map[string]any{"evaluationFrequency": "PT15M", "windowSize": "PT5M"}),
			ReasonInvalidProperty, "greater than or equal",
		},
		{"no profiles", res(TypeAutoscaleSettings, "as", map[string]any{}), ReasonInvalidProperty, "at least one profile"},
		{"min above max", res(TypeAutoscaleSettings, "as", capacity("3", "2", "2")), ReasonInvalidProperty, "capacity is not valid"},
		{"default above max", res(TypeAutoscaleSettings, "as", capacity("1", "2", "5")), ReasonInvalidProperty, "capacity is not valid"},
		{"sqr no scopes", res(TypeScheduledQueryRules, "q", map[string]any{}), ReasonInvalidProperty, "scope"},
		{
			"sqr no criteria",
			res(TypeScheduledQueryRules, "q", map[string]any{"scopes": []any{ws}}),
			ReasonInvalidProperty, "criteria",
		},
		{
			"dcr undeclared destination",
			res(TypeDataCollectionRules, "d", map[string]any{
				"destinations": map[string]any{"logAnalytics": []any{map[string]any{"name": "la"}}},
				"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-Syslog"}, "destinations": []any{"other"}}},
			}),
			ReasonMalformedProperties, "'other'",
		},
		{"webtest no locations", res(TypeWebTests, "w", map[string]any{"SyntheticMonitorId": "w", "Name": "w", "Kind": "ping"}), ReasonInvalidProperty, "location"},
		{
			"webtest frequency",
			res(TypeWebTests, "w", map[string]any{
				"SyntheticMonitorId": "w", "Name": "w", "Kind": "standard", "Locations": []any{map[string]any{"Id": "x"}}, "Frequency": float64(60),
			}),
			ReasonInvalidProperty, "frequency",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := New(nil).Put(tc.res, "2023-01-01")
			wantBadRequest(t, err, tc.code, tc.contains)
		})
	}
}

func TestSolutionRequiresPlanAndWorkspace(t *testing.T) {
	m := New(nil)

	r := res(TypeSolutions, "ContainerInsights(ws1)", map[string]any{"workspaceResourceId": ws})
	if _, _, err := m.Put(r, ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("Put without plan = %v, want InvalidArgument", err)
	}

	r.Extra = map[string]any{"plan": map[string]any{"name": "ContainerInsights(ws1)", "publisher": "Microsoft", "product": "OMSGallery/ContainerInsights"}}

	stored, created, err := m.Put(r, "")
	if err != nil || !created || stored.Properties["provisioningState"] != "Succeeded" {
		t.Fatalf("Put = %v created=%v props=%v", err, created, stored.Properties)
	}
}

func TestComputedFieldsFixedAtCreate(t *testing.T) {
	m := New(nil)
	props := func() map[string]any {
		return map[string]any{
			"destinations": map[string]any{"azureMonitorMetrics": map[string]any{"name": "m"}},
			"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-InsightsMetrics"}, "destinations": []any{"m"}}},
		}
	}

	first, created, err := m.Put(res(TypeDataCollectionRules, "dcr", props()), "2023-03-11")
	if err != nil || !created {
		t.Fatalf("create: %v %v", err, created)
	}

	id, _ := first.Properties["immutableId"].(string)
	if !strings.HasPrefix(id, "dcr-") || len(id) != len("dcr-")+immutableIDHexLen {
		t.Fatalf("immutableId = %q", id)
	}

	second, created, err := m.Put(res(TypeDataCollectionRules, "dcr", props()), "2023-03-11")
	if err != nil || created || second.Properties["immutableId"] != id {
		t.Fatalf("update: err=%v created=%v id=%v want %s", err, created, second.Properties["immutableId"], id)
	}

	sqr := func() *Resource {
		return res(TypeScheduledQueryRules, "q", map[string]any{
			"scopes": []any{ws}, "criteria": map[string]any{"allOf": []any{map[string]any{"query": "Heartbeat"}}},
		})
	}

	if _, _, err := m.Put(sqr(), "2023-03-15-preview"); err != nil {
		t.Fatal(err)
	}

	got, _, err := m.Put(sqr(), "2024-01-01-preview")
	if err != nil || got.Properties["createdWithApiVersion"] != "2023-03-15-preview" || got.Extra["kind"] != "LogAlert" {
		t.Fatalf("update: %v props=%v extra=%v", err, got.Properties, got.Extra)
	}
}

func TestMetricAlertDefaults(t *testing.T) {
	got, _, err := New(nil).Put(res(TypeMetricAlerts, "ma", map[string]any{"severity": float64(3)}), "")
	if err != nil || got.Properties["autoMitigate"] != true || got.Properties["provisioningState"] != "Succeeded" {
		t.Fatalf("Put = %v %v", err, got.Properties)
	}
}

func TestListAndPurge(t *testing.T) {
	m := New(nil)

	for _, r := range []*Resource{
		res(TypeActionGroups, "b", map[string]any{"groupShortName": "b"}),
		res(TypeActionGroups, "a", map[string]any{"groupShortName": "a"}),
		{Subscription: sub, ResourceGroup: "other", Type: TypeActionGroups, Name: "c", Properties: map[string]any{"groupShortName": "c"}},
	} {
		if _, _, err := m.Put(r, ""); err != nil {
			t.Fatal(err)
		}
	}

	if got := m.List(sub, rg, TypeActionGroups); len(got) != 2 || got[0].Name != "a" {
		t.Fatalf("List rg = %v", got)
	}

	if got := m.List(sub, "", TypeActionGroups); len(got) != 3 {
		t.Fatalf("List sub = %d, want 3", len(got))
	}

	if removed := m.PurgeResourceGroup(sub, "RG-1"); len(removed) != 2 {
		t.Fatalf("purged %d, want 2", len(removed))
	}

	if _, ok := m.Get(sub, "other", TypeActionGroups, "C"); !ok {
		t.Fatal("other group's action group was purged or lookup is case-sensitive")
	}
}

func TestDiagnosticSettingRules(t *testing.T) {
	m := New(nil)
	sa := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa1"
	logs := func(entries ...map[string]any) []any {
		out := make([]any, 0, len(entries))
		for _, e := range entries {
			out = append(out, e)
		}

		return out
	}

	if _, _, err := m.PutDiagnosticSetting(ws, "none", map[string]any{}); err == nil {
		t.Fatal("setting with no destination accepted")
	}

	_, _, err := m.PutDiagnosticSetting(ws, "bad", map[string]any{"workspaceId": ws, "logs": logs(map[string]any{"category": "Nope", "enabled": true})})
	wantBadRequest(t, err, ReasonInvalidProperty, "Category 'Nope'")

	ds, created, err := m.PutDiagnosticSetting(strings.TrimPrefix(ws, "/"), "ds1", map[string]any{
		"workspaceId": ws, "logs": logs(map[string]any{"categoryGroup": "allLogs", "enabled": true}),
	})
	if err != nil || !created || ds.ResourceURI != ws {
		t.Fatalf("Put ds1 = %v created=%v uri=%q", err, created, ds.ResourceURI)
	}

	_, _, err = m.PutDiagnosticSetting(ws, "ds2", map[string]any{
		"workspaceId": strings.ToUpper(ws), "logs": logs(map[string]any{"category": "Audit", "enabled": true}),
	})
	wantBadRequest(t, err, ReasonInvalidProperty, "is already used in diagnostic setting 'ds1' for category 'Audit'")

	// A different sink for the same category is fine.
	if _, _, err := m.PutDiagnosticSetting(ws, "ds2", map[string]any{
		"storageAccountId": sa, "logs": logs(map[string]any{"category": "Audit", "enabled": true}),
	}); err != nil {
		t.Fatalf("other sink rejected: %v", err)
	}

	for i := 3; i <= maxDiagnosticSettings; i++ {
		name := "ds" + string(rune('0'+i))
		if _, _, err := m.PutDiagnosticSetting(ws, name, map[string]any{"marketplacePartnerId": "p" + name}); err != nil {
			t.Fatalf("Put %s: %v", name, err)
		}
	}

	_, _, err = m.PutDiagnosticSetting(ws, "ds6", map[string]any{"marketplacePartnerId": "p6"})
	wantBadRequest(t, err, ReasonInvalidProperty, "maximum")

	// Updating an existing setting is not a sixth one.
	if _, created, err := m.PutDiagnosticSetting(ws, "DS5", map[string]any{"marketplacePartnerId": "p5b"}); err != nil || created {
		t.Fatalf("update ds5 = %v created=%v", err, created)
	}
}

func TestDiagnosticSettingsMoveAndPurge(t *testing.T) {
	m := New(nil)
	vm := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm1"

	if _, _, err := m.PutDiagnosticSetting(vm, "d", map[string]any{"workspaceId": ws}); err != nil {
		t.Fatal(err)
	}

	m.MoveDiagnostics(scope.Move{ResourceID: vm, OldRoot: "/subscriptions/sub-1/resourceGroups/rg-1", NewRoot: "/subscriptions/sub-1/resourceGroups/rg-2"})

	moved := strings.Replace(vm, "rg-1", "rg-2", 1)
	if _, ok := m.GetDiagnosticSetting(moved, "d"); !ok {
		t.Fatal("setting did not move")
	}

	m.PurgeResourceGroup(sub, "rg-2")

	if got := m.ListDiagnosticSettings(moved); len(got) != 0 {
		t.Fatalf("settings after purge = %d", len(got))
	}
}

func TestCategories(t *testing.T) {
	cats, known := Categories(ws)
	if !known || !findCategory(cats, "Audit", CategoryLogs) || !findCategory(cats, "AllMetrics", CategoryMetrics) {
		t.Fatalf("workspace categories = %+v", cats)
	}

	if audit := expandGroup(cats, GroupAudit); len(audit) != 1 || audit[0] != "Audit" {
		t.Fatalf("audit group = %v", audit)
	}

	blob := "/subscriptions/s/resourceGroups/r/providers/Microsoft.Storage/storageAccounts/sa/blobServices/default"
	if cats, known := Categories(blob); !known || !findCategory(cats, "StorageWrite", CategoryLogs) {
		t.Fatalf("blob categories = %+v", cats)
	}

	if cats, known := Categories("/subscriptions/s/resourceGroups/r/providers/Contoso.X/things/t"); known || len(cats) != 1 {
		t.Fatalf("unknown type categories = %+v known=%v", cats, known)
	}
}

func TestTestNotifications(t *testing.T) {
	m := New(nil)

	if _, err := m.CreateTestNotification("ag", map[string]any{"emailReceivers": []any{map[string]any{"name": "e"}}}); err == nil {
		t.Fatal("missing alertType accepted")
	}

	if _, err := m.CreateTestNotification("ag", map[string]any{"alertType": "budget"}); err == nil {
		t.Fatal("no receivers accepted")
	}

	n, err := m.CreateTestNotification("ag", map[string]any{
		"alertType":        "budget",
		"emailReceivers":   []any{map[string]any{"name": "e"}},
		"webhookReceivers": []any{map[string]any{"name": "w"}},
	})
	if err != nil || n.State != "Complete" || len(n.Details) != 2 || n.Details[0].MechanismType != "Email" {
		t.Fatalf("notification = %+v %v", n, err)
	}

	if got, ok := m.TestNotificationByID(n.ID); !ok || got.ActionGroupID != "ag" {
		t.Fatalf("lookup = %+v %v", got, ok)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := New(nil)

	if _, _, err := src.Put(res(TypeActionGroups, "ag", map[string]any{"groupShortName": "ag"}), ""); err != nil {
		t.Fatal(err)
	}

	if _, _, err := src.PutDiagnosticSetting(ws, "d", map[string]any{"workspaceId": ws}); err != nil {
		t.Fatal(err)
	}

	n, err := src.CreateTestNotification("ag", map[string]any{"alertType": "x", "smsReceivers": []any{map[string]any{"name": "s"}}})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(nil)
	if err := dst.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}

	if _, ok := dst.Get(sub, rg, TypeActionGroups, "ag"); !ok {
		t.Error("action group lost")
	}

	if _, ok := dst.GetDiagnosticSetting(ws, "d"); !ok {
		t.Error("diagnostic setting lost")
	}

	if _, ok := dst.TestNotificationByID(n.ID); !ok {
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
		if got, ok := ParseDuration(in); !ok || got != want {
			t.Errorf("ParseDuration(%q) = %v %v, want %v", in, got, ok, want)
		}
	}

	for _, bad := range []string{"", "5M", "PT", "PTXM", "P", "PT5Q"} {
		if _, ok := ParseDuration(bad); ok {
			t.Errorf("ParseDuration(%q) ok, want false", bad)
		}
	}
}
