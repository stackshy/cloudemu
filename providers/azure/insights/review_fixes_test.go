package insights

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

func webTest(props map[string]any) *driver.Resource {
	base := map[string]any{
		"SyntheticMonitorId": "wt", "Name": "wt", "Kind": "standard",
		"Locations": []any{map[string]any{"Id": "us-va-ash-azr"}}, "Frequency": float64(300),
	}

	for k, v := range props {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}

	return res(driver.TypeWebTests, "wt", base)
}

func TestWebTestRequiredFields(t *testing.T) {
	m := New(config.NewOptions())

	for _, field := range []string{"SyntheticMonitorId", "Name"} {
		_, _, err := m.CreateOrUpdateResource(t.Context(), webTest(map[string]any{field: nil}), "2022-06-15")
		wantBadRequest(t, err, driver.ReasonInvalidDefinition, field)
	}

	_, _, err := m.CreateOrUpdateResource(t.Context(), webTest(map[string]any{"Kind": "tcp"}), "2022-06-15")
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "kind")

	for _, kind := range []string{"ping", "multistep", "standard"} {
		got, _, err := m.CreateOrUpdateResource(t.Context(), webTest(map[string]any{"Kind": kind}), "2022-06-15")
		if err != nil || got.Properties["provisioningState"] != "Succeeded" {
			t.Fatalf("kind %s: %v %v", kind, err, got)
		}
	}
}

func TestScheduledQueryRuleDurations(t *testing.T) {
	m := New(config.NewOptions())
	rule := func(extra map[string]any) *driver.Resource {
		p := map[string]any{"scopes": []any{ws}, "criteria": map[string]any{"allOf": []any{map[string]any{"query": "Heartbeat"}}}}
		for k, v := range extra {
			p[k] = v
		}

		return res(driver.TypeScheduledQueryRules, "q", p)
	}

	// Azure documents no ordering between the window and the frequency.
	if _, _, err := m.CreateOrUpdateResource(t.Context(), rule(map[string]any{"evaluationFrequency": "PT15M", "windowSize": "PT5M"}), "2023-03-15-preview"); err != nil {
		t.Fatalf("short window rejected: %v", err)
	}

	_, _, err := m.CreateOrUpdateResource(t.Context(), rule(map[string]any{"muteActionsDuration": "soon"}), "2023-03-15-preview")
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "muteActionsDuration")

	_, _, err = m.CreateOrUpdateResource(t.Context(), rule(map[string]any{"severity": float64(9)}), "2023-03-15-preview")
	wantBadRequest(t, err, driver.ReasonInvalidDefinition, "Severity")
}

func TestRecreatedDCRGetsNewImmutableID(t *testing.T) {
	m := New(config.NewOptions())
	dcr := func() *driver.Resource {
		return res(driver.TypeDataCollectionRules, "dcr", map[string]any{
			"destinations": map[string]any{"azureMonitorMetrics": map[string]any{"name": "m"}},
			"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-InsightsMetrics"}, "destinations": []any{"m"}}},
		})
	}

	first, _, err := m.CreateOrUpdateResource(t.Context(), dcr(), "2023-03-11")
	if err != nil {
		t.Fatal(err)
	}

	if existed, err := m.DeleteResource(t.Context(), ref(driver.TypeDataCollectionRules, "dcr")); err != nil || !existed {
		t.Fatalf("delete = %v %v", existed, err)
	}

	second, created, err := m.CreateOrUpdateResource(t.Context(), dcr(), "2023-03-11")
	if err != nil || !created || second.Properties["immutableId"] == first.Properties["immutableId"] {
		t.Fatalf("recreate: %v created=%v ids %v %v", err, created, first.Properties["immutableId"], second.Properties["immutableId"])
	}
}

func TestUncatalogedTypeAcceptsAnyCategory(t *testing.T) {
	m := New(config.NewOptions())
	site := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Web/sites/fn1"
	sa := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa1"

	if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), site, "d", map[string]any{
		"workspaceId": ws, "logs": []any{map[string]any{"category": "FunctionAppLogs", "enabled": true}},
	}); err != nil {
		t.Fatalf("FunctionAppLogs rejected: %v", err)
	}

	if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), sa, "d", map[string]any{
		"workspaceId": ws, "metrics": []any{map[string]any{"category": "Capacity", "enabled": true}},
	}); err != nil {
		t.Fatalf("storage Capacity rejected: %v", err)
	}

	cats, _ := categories(ws)
	if !findCategory(cats, "Jobs", driver.CategoryLogs) {
		t.Fatalf("workspace Jobs category missing: %+v", cats)
	}
}

func TestMalformedDestinationRejected(t *testing.T) {
	for _, dest := range []string{"w1", "/subscriptions/s/resourceGroups/r", "not/a/resource/id"} {
		_, _, err := New(config.NewOptions()).CreateOrUpdateDiagnosticSetting(t.Context(), ws, "d", map[string]any{"workspaceId": dest})
		if err == nil || cerrors.ReasonOf(err) != "" {
			t.Fatalf("destination %q: err=%v code=%q, want plain InvalidArgument", dest, err, cerrors.ReasonOf(err))
		}
	}
}

func TestDiagnosticSettingLimitUnderConcurrency(t *testing.T) {
	m := New(config.NewOptions())

	var (
		wg sync.WaitGroup
		mu sync.Mutex
		ok int
	)

	for i := range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			name := "d" + strconv.Itoa(i)
			if _, _, err := m.CreateOrUpdateDiagnosticSetting(t.Context(), ws, name, map[string]any{"marketplacePartnerId": "p" + name}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	stored, err := m.ListDiagnosticSettings(t.Context(), ws)
	if err != nil || ok != maxDiagnosticSettings || len(stored) != maxDiagnosticSettings {
		t.Fatalf("accepted %d, stored %d, want %d (%v)", ok, len(stored), maxDiagnosticSettings, err)
	}
}

func TestConcurrentCreateReportsOneCreated(t *testing.T) {
	m := New(config.NewOptions())

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, c, err := m.CreateOrUpdateResource(t.Context(), res(driver.TypeActionGroups, "ag", map[string]any{"groupShortName": "ag"}), "2023-01-01")
			if err == nil && c {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if created != 1 {
		t.Fatalf("created reported %d times, want 1", created)
	}
}

func TestTestNotificationsExpire(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m, ag := newWithActionGroup(t, config.NewOptions(config.WithClock(clock)))
	body := map[string]any{"alertType": "budget", "emailReceivers": []any{map[string]any{"name": "e"}}}

	old, err := m.CreateTestNotification(t.Context(), ag, body)
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(notificationRetention + time.Minute)

	if _, err := m.GetTestNotification(t.Context(), ag, old.ID); err == nil {
		t.Fatal("expired notification still readable")
	}

	fresh, err := m.CreateTestNotification(t.Context(), ag, body)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := m.notifications.Get(old.ID); ok {
		t.Fatal("expired notification not purged")
	}

	if _, err := m.GetTestNotification(t.Context(), ag, fresh.ID); err != nil {
		t.Fatal("fresh notification missing")
	}
}
