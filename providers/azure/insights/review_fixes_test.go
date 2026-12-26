package insights

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func webTest(props map[string]any) *Resource {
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

	return res(TypeWebTests, "wt", base)
}

func TestWebTestRequiredFields(t *testing.T) {
	m := New(nil)

	for _, field := range []string{"SyntheticMonitorId", "Name"} {
		_, _, err := m.Put(webTest(map[string]any{field: nil}), "2022-06-15")
		wantBadRequest(t, err, ReasonInvalidProperty, field)
	}

	_, _, err := m.Put(webTest(map[string]any{"Kind": "tcp"}), "2022-06-15")
	wantBadRequest(t, err, ReasonInvalidProperty, "kind")

	for _, kind := range []string{"ping", "multistep", "standard"} {
		got, _, err := m.Put(webTest(map[string]any{"Kind": kind}), "2022-06-15")
		if err != nil || got.Properties["provisioningState"] != "Succeeded" {
			t.Fatalf("kind %s: %v %v", kind, err, got)
		}
	}
}

func TestScheduledQueryRuleDurations(t *testing.T) {
	m := New(nil)
	rule := func(extra map[string]any) *Resource {
		p := map[string]any{"scopes": []any{ws}, "criteria": map[string]any{"allOf": []any{map[string]any{"query": "Heartbeat"}}}}
		for k, v := range extra {
			p[k] = v
		}

		return res(TypeScheduledQueryRules, "q", p)
	}

	// Azure documents no ordering between the window and the frequency.
	if _, _, err := m.Put(rule(map[string]any{"evaluationFrequency": "PT15M", "windowSize": "PT5M"}), "2023-03-15-preview"); err != nil {
		t.Fatalf("short window rejected: %v", err)
	}

	_, _, err := m.Put(rule(map[string]any{"muteActionsDuration": "soon"}), "2023-03-15-preview")
	wantBadRequest(t, err, ReasonInvalidProperty, "muteActionsDuration")

	_, _, err = m.Put(rule(map[string]any{"severity": float64(9)}), "2023-03-15-preview")
	wantBadRequest(t, err, ReasonInvalidProperty, "Severity")
}

func TestRecreatedDCRGetsNewImmutableID(t *testing.T) {
	m := New(nil)
	dcr := func() *Resource {
		return res(TypeDataCollectionRules, "dcr", map[string]any{
			"destinations": map[string]any{"azureMonitorMetrics": map[string]any{"name": "m"}},
			"dataFlows":    []any{map[string]any{"streams": []any{"Microsoft-InsightsMetrics"}, "destinations": []any{"m"}}},
		})
	}

	first, _, err := m.Put(dcr(), "2023-03-11")
	if err != nil {
		t.Fatal(err)
	}

	m.Delete(sub, rg, TypeDataCollectionRules, "dcr")

	second, created, err := m.Put(dcr(), "2023-03-11")
	if err != nil || !created || second.Properties["immutableId"] == first.Properties["immutableId"] {
		t.Fatalf("recreate: %v created=%v ids %v %v", err, created, first.Properties["immutableId"], second.Properties["immutableId"])
	}
}

func TestUncatalogedTypeAcceptsAnyCategory(t *testing.T) {
	m := New(nil)
	site := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Web/sites/fn1"
	sa := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa1"

	if _, _, err := m.PutDiagnosticSetting(site, "d", map[string]any{
		"workspaceId": ws, "logs": []any{map[string]any{"category": "FunctionAppLogs", "enabled": true}},
	}); err != nil {
		t.Fatalf("FunctionAppLogs rejected: %v", err)
	}

	if _, _, err := m.PutDiagnosticSetting(sa, "d", map[string]any{
		"workspaceId": ws, "metrics": []any{map[string]any{"category": "Capacity", "enabled": true}},
	}); err != nil {
		t.Fatalf("storage Capacity rejected: %v", err)
	}

	cats, _ := Categories(ws)
	if !findCategory(cats, "Jobs", CategoryLogs) {
		t.Fatalf("workspace Jobs category missing: %+v", cats)
	}
}

func TestMalformedDestinationRejected(t *testing.T) {
	for _, dest := range []string{"w1", "/subscriptions/s/resourceGroups/r", "not/a/resource/id"} {
		_, _, err := New(nil).PutDiagnosticSetting(ws, "d", map[string]any{"workspaceId": dest})
		if err == nil || cerrors.ReasonOf(err) != "" {
			t.Fatalf("destination %q: err=%v reason=%q, want plain InvalidArgument", dest, err, cerrors.ReasonOf(err))
		}
	}
}

func TestDiagnosticSettingLimitUnderConcurrency(t *testing.T) {
	m := New(nil)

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
			if _, _, err := m.PutDiagnosticSetting(ws, name, map[string]any{"marketplacePartnerId": "p" + name}); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	if ok != maxDiagnosticSettings || len(m.ListDiagnosticSettings(ws)) != maxDiagnosticSettings {
		t.Fatalf("accepted %d, stored %d, want %d", ok, len(m.ListDiagnosticSettings(ws)), maxDiagnosticSettings)
	}
}

func TestConcurrentCreateReportsOneCreated(t *testing.T) {
	m := New(nil)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, c, err := m.Put(res(TypeActionGroups, "ag", map[string]any{"groupShortName": "ag"}), "2023-01-01")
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
	m := New(config.NewOptions(config.WithClock(clock)))
	body := map[string]any{"alertType": "budget", "emailReceivers": []any{map[string]any{"name": "e"}}}

	old, err := m.CreateTestNotification("ag", body)
	if err != nil {
		t.Fatal(err)
	}

	clock.Advance(notificationRetention + time.Minute)

	if _, ok := m.TestNotificationByID(old.ID); ok {
		t.Fatal("expired notification still readable")
	}

	fresh, err := m.CreateTestNotification("ag", body)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := m.notifications.Get(old.ID); ok {
		t.Fatal("expired notification not purged")
	}

	if _, ok := m.TestNotificationByID(fresh.ID); !ok {
		t.Fatal("fresh notification missing")
	}
}
