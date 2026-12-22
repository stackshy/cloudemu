package clouddns

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func TestValidateRecordSetRrdata(t *testing.T) {
	cases := []struct {
		rtype, value string
		ok           bool
	}{
		{"A", "1.2.3.4", true}, {"A", "x", false},
		{"CNAME", "a.ex.com.", true}, {"CNAME", "a.ex.com", false},
		{"NS", "ns.ex.com.", true}, {"PTR", "host", false},
		{"MX", "10 mail.ex.com.", true}, {"MX", "mail.ex.com.", false}, {"MX", "70000 mail.ex.com.", false},
		{"SRV", "1 2 3 t.ex.com.", true}, {"SRV", "1 2", false},
		{"CAA", `0 issue "ca.example"`, true}, {"CAA", `x issue "ca"`, false}, {"CAA", `0 is_sue "ca"`, false},
		{"TXT", "plain", true}, {"TXT", `"a b" "c\"d"`, true}, {"TXT", `"open`, false},
		{"SOA", "ns. admin. 1 2 3 4 5", true}, {"SOA", "ns. admin. 1 2", false},
		{"ZZZ", "x", false},
	}

	m := newTestMock()

	for _, c := range cases {
		err := m.ValidateRecordSet(&driver.RecordConfig{Type: c.rtype, Values: []string{c.value}})
		if (err == nil) != c.ok {
			t.Errorf("%s %q: err=%v, want ok=%v", c.rtype, c.value, err, c.ok)
		}
	}

	if err := m.ValidateRecordSet(&driver.RecordConfig{Type: "CNAME", Values: []string{"a.", "b."}}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("two CNAME values: %v", err)
	}
}

func TestValidateRecordSetRouting(t *testing.T) {
	item := []driver.WRRItem{{Weight: 1, Rrdatas: []string{"1.1.1.1"}}}
	geo := &driver.GeoPolicy{Items: []driver.GeoItem{{Location: "us-east1", Rrdatas: []string{"1.1.1.1"}}}}
	ext := &driver.HealthCheckedTargets{ExternalEndpoints: []string{"8.8.8.8"}}

	cases := map[string]struct {
		cfg driver.RecordConfig
		ok  bool
	}{
		"wrr":      {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{WRR: &driver.WRRPolicy{Items: item}}}, true},
		"geo":      {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{Geo: geo}}, true},
		"empty":    {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{}}, false},
		"two":      {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{Geo: geo, WRR: &driver.WRRPolicy{Items: item}}}, false},
		"noItems":  {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{WRR: &driver.WRRPolicy{}}}, false},
		"withData": {driver.RecordConfig{Values: []string{"1.1.1.1"}, RoutingPolicy: &driver.RoutingPolicy{Geo: geo}}, false},
		"negative": {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{
			WRR: &driver.WRRPolicy{Items: []driver.WRRItem{{Weight: -1, Rrdatas: []string{"1.1.1.1"}}}}}}, false},
		"pbNoBackup": {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{
			PrimaryBackup: &driver.PrimaryBackupPolicy{PrimaryTargets: ext}}}, false},
		"extNoHealthCheck": {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{
			PrimaryBackup: &driver.PrimaryBackupPolicy{PrimaryTargets: ext, BackupGeoTargets: geo}}}, false},
		"pb": {driver.RecordConfig{RoutingPolicy: &driver.RoutingPolicy{HealthCheck: "hc",
			PrimaryBackup: &driver.PrimaryBackupPolicy{PrimaryTargets: ext, BackupGeoTargets: geo}}}, true},
	}

	m := newTestMock()

	for name, c := range cases {
		c.cfg.Type = "A"
		if err := m.ValidateRecordSet(&c.cfg); (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", name, err, c.ok)
		}
	}
}

func TestDNSSECChangeOnlyWhileOff(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", DNSSECConfig: &driver.DNSSECConfig{State: "on"}})
	if err != nil {
		t.Fatal(err)
	}

	update := func(c driver.DNSSECConfig) error {
		_, uerr := m.UpdateZone(ctx, driver.ZoneConfig{Name: "z", DNSSECConfig: &c})
		return uerr
	}

	if err := update(driver.DNSSECConfig{State: "on", NonExistence: "nsec"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("nonExistence while on: %v", err)
	}

	spec := []driver.DNSKeySpec{{KeyType: "keySigning", KeyLength: 4096}}
	if err := update(driver.DNSSECConfig{State: "on", DefaultKeySpecs: spec}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("key specs while on: %v", err)
	}

	if err := update(driver.DNSSECConfig{State: "on", NonExistence: "nsec3"}); err != nil {
		t.Fatalf("same effective value: %v", err)
	}

	if err := update(driver.DNSSECConfig{State: "off", NonExistence: "nsec", DefaultKeySpecs: spec}); err != nil {
		t.Fatalf("turning off with new specs: %v", err)
	}

	if err := update(driver.DNSSECConfig{State: "bogus"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad state: %v", err)
	}
}

func TestOnePolicyPerNetwork(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	full := "https://www.googleapis.com/compute/v1/projects/p/global/networks/n"

	if _, err := m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "a", Networks: []string{full}}); err != nil {
		t.Fatal(err)
	}

	_, err := m.CreatePolicy(ctx, "p", &driver.GCPPolicy{Name: "b", Networks: []string{"projects/p/global/networks/n"}})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("second policy: %v", err)
	}

	if _, err = m.UpdatePolicy(ctx, "p", &driver.GCPPolicy{Name: "a", Networks: []string{full}}); err != nil {
		t.Fatalf("self update: %v", err)
	}

	if _, err = m.CreateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "r1", Networks: []string{full}}); err != nil {
		t.Fatal(err)
	}

	if _, err = m.CreateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "r2"}); err != nil {
		t.Fatal(err)
	}

	_, err = m.UpdateResponsePolicy(ctx, "p", &driver.GCPResponsePolicy{Name: "r2", Networks: []string{full}})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("second response policy: %v", err)
	}
}

func TestChangeLogSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", DNSName: "ex.com."})
	if err != nil {
		t.Fatal(err)
	}

	rec := driver.RecordInfo{Name: "a.ex.com.", Type: "A", TTL: 60, RoutingPolicy: &driver.RoutingPolicy{
		WRR: &driver.WRRPolicy{Items: []driver.WRRItem{{Weight: 1, Rrdatas: []string{"1.1.1.1"}}}},
	}}
	for range 2 {
		if _, err = m.AppendChange(ctx, zone.ID, &driver.GCPChange{Additions: []driver.RecordInfo{rec}}); err != nil {
			t.Fatal(err)
		}
	}

	raw, err := m.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}

	restored := newTestMock()
	if err = restored.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	log, err := restored.ListChanges(ctx, zone.ID)
	if err != nil || len(log) != 2 || log[1].ID != "1" || log[0].Additions[0].RoutingPolicy.WRR.Items[0].Weight != 1 {
		t.Fatalf("restored log: %v %+v", err, log)
	}

	if err = restored.DeleteZone(ctx, zone.ID); err != nil {
		t.Fatal(err)
	}

	if _, err = restored.ListChanges(ctx, zone.ID); !cerrors.IsNotFound(err) {
		t.Fatalf("changes of a deleted zone: %v", err)
	}

	if _, err = restored.AppendChange(ctx, zone.ID, &driver.GCPChange{}); !cerrors.IsNotFound(err) {
		t.Fatalf("append to a deleted zone: %v", err)
	}
}

func TestTXTCharacterStringLimit(t *testing.T) {
	long := strings.Repeat("a", 255)
	m := newTestMock()

	cases := map[string]bool{
		long: true, long + "a": false, `"` + long + `" "` + long + `"`: true, `"` + long + `a"`: false,
		`"` + strings.Repeat(`\"`, 255) + `"`: true, strings.Repeat(`\059`, 255): true, long + " " + long: true,
	}
	for v, ok := range cases {
		if err := m.ValidateRecordSet(&driver.RecordConfig{Type: "TXT", Values: []string{v}}); (err == nil) != ok {
			t.Errorf("len %d: err=%v, want ok=%v", len(v), err, ok)
		}
	}
}

func TestRestoreBackfillsDNSName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", Tags: map[string]string{driver.GCPDNSNameTag: "ex.com."}})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := m.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}

	restored := newTestMock()
	if err = restored.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	got, err := restored.GetZone(ctx, zone.ID)
	if err != nil || got.DNSName != "ex.com." {
		t.Fatalf("restored DNSName: %v %+v", err, got)
	}
}

func TestApplyChangeIsAtomic(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	a := driver.RecordConfig{ZoneID: zone.ID, Name: "a.", Type: "A", Values: []string{"1.1.1.1"}}
	if _, err = m.CreateRecord(ctx, a); err != nil {
		t.Fatal(err)
	}

	del := []driver.RecordInfo{{Name: "a.", Type: "A"}}
	bad := []driver.RecordConfig{a, {ZoneID: zone.ID, Name: "m.", Type: "MX", Values: []string{"x"}}}

	if err = m.ApplyChange(ctx, zone.ID, del, bad); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad addition: %v", err)
	}

	if _, err = m.GetRecord(ctx, zone.ID, "a.", "A"); err != nil {
		t.Fatalf("deletion applied by a rejected change: %v", err)
	}

	if err = m.ApplyChange(ctx, zone.ID, nil, []driver.RecordConfig{a}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate: %v", err)
	}

	if err = m.ApplyChange(ctx, zone.ID, del, []driver.RecordConfig{a}); err != nil {
		t.Fatalf("replace: %v", err)
	}
}

func TestApplyChangeValidatesEveryRecordFirst(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	a := driver.RecordConfig{ZoneID: zone.ID, Name: "a.", Type: "A", Values: []string{"1.1.1.1"}}
	if _, err = m.CreateRecord(ctx, a); err != nil {
		t.Fatal(err)
	}

	del := []driver.RecordInfo{{Name: "a.", Type: "A"}}
	noName, noType, negative, noData := a, a, a, a
	noName.Name, noType.Type, negative.TTL, noData.Values = "", "", -1, nil

	for label, add := range map[string]driver.RecordConfig{"name": noName, "type": noType, "ttl": negative, "data": noData} {
		if err = m.ApplyChange(ctx, zone.ID, del, []driver.RecordConfig{add}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s: %v", label, err)
		}

		if _, err = m.GetRecord(ctx, zone.ID, "a.", "A"); err != nil {
			t.Fatalf("%s: record lost: %v", label, err)
		}
	}

	bad := append(del, driver.RecordInfo{Type: "A"})
	if err = m.ApplyChange(ctx, zone.ID, bad, nil); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("unnamed deletion: %v", err)
	}

	if _, err = m.GetRecord(ctx, zone.ID, "a.", "A"); err != nil {
		t.Fatalf("record lost: %v", err)
	}
}
