package postgresflex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func armCode(err error) string { return cerrors.ReasonOf(err) }

func parameterServer(t *testing.T, cfg rdsdriver.InstanceConfig) *Mock { //nolint:gocritic // test literal
	t.Helper()

	m := newTestMock()
	cfg.ID = "srv"

	_, err := m.CreateInstance(context.Background(), cfg)
	requireNoError(t, err)

	return m
}

// TestCatalogDefaultsAreAllowed checks every entry: a known type, a range or
// pattern that parses, and a default the same entry accepts.
func TestCatalogDefaultsAreAllowed(t *testing.T) {
	catalog := loadCatalog()
	assertEqual(t, 8, len(catalog))

	for major, params := range catalog {
		if len(params) < 300 {
			t.Errorf("version %d has only %d parameters", major, len(params))
		}

		for name, p := range params {
			switch p.Type {
			case typeBoolean, typeInteger, typeNumeric, typeEnumeration, typeSet, typeString:
			default:
				t.Errorf("%s (%d): unknown type %q", name, major, p.Type)
			}

			if p.Kind == kindReadOnly {
				continue
			}

			defaults := []string{p.Default}
			for _, s := range p.Sizes {
				defaults = append(defaults, s.value)
			}

			for _, v := range defaults {
				if v != "" && !p.allows(v) {
					t.Errorf("%s (%d): default %q is outside %q", name, major, v, p.Allowed)
				}
			}
		}
	}
}

func TestSetConfigurationChecksType(t *testing.T) {
	ctx := context.Background()
	m := parameterServer(t, rdsdriver.InstanceConfig{EngineVersion: "16"})

	for _, tc := range []struct {
		name, value string
		ok          bool
	}{
		{"max_connections", "200", true}, {"max_connections", "abc", false}, {"max_connections", "24", false},
		{"max_connections", "5001", false}, {"max_connections", "", false}, {"max_connections", "1.5", false},
		{"log_min_duration_statement", "-1", true}, {"log_min_duration_statement", "-2", false},
		{"random_page_cost", "1.1", true}, {"random_page_cost", "-1", false}, {"random_page_cost", "NaN", false},
		{"checkpoint_completion_target", "1.01", false},
		{"autovacuum", "off", true}, {"autovacuum", "maybe", false},
		{"wal_level", "logical", true}, {"wal_level", "minimal", false},
		{"azure.extensions", "PG_TRGM,uuid-ossp", true}, {"azure.extensions", "", true}, {"azure.extensions", "nope", false},
		{"TimeZone", "Europe/Berlin", true}, {"timezone", "Bad Zone!", false},
		{"DateStyle", "ISO, DMY", true}, {"DateStyle", "ISO, XYZ", false},
		{"ssl", "on", false}, // read-only
	} {
		got, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: tc.name, Value: tc.value})

		switch {
		case tc.ok && (err != nil || got.Value != tc.value):
			t.Errorf("%s=%q: %+v, %v", tc.name, tc.value, got, err)
		case !tc.ok && (!cerrors.IsInvalidArgument(err) || armCode(err) != "InvalidParameterValue"):
			t.Errorf("%s=%q: error = %v, want InvalidParameterValue", tc.name, tc.value, err)
		}
	}

	// A refused value leaves the last good one.
	got, err := m.GetConfiguration(ctx, "srv", "max_connections")
	requireNoError(t, err)
	assertEqual(t, "200", got.Value)

	if _, err := m.GetConfiguration(ctx, "nope", "max_connections"); !cerrors.IsNotFound(err) {
		t.Errorf("get on a missing server = %v", err)
	}
}

func TestConfigurationDefaultsFollowServer(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct{ sku, name, want string }{
		{"Standard_B1ms", "max_connections", "50"}, {"Standard_B2s", "max_connections", "429"},
		{"Standard_B2ms", "max_connections", "859"}, {"Standard_D4ds_v5", "max_connections", "1718"},
		{"Standard_E2s_v3", "max_connections", "1718"}, {"Standard_D2s_v3", "wal_buffers", "2048"},
		{"Standard_D8s_v3", "wal_buffers", "16384"}, {"Standard_D2s_v3", "max_wal_size", "12288"},
	} {
		m := parameterServer(t, rdsdriver.InstanceConfig{InstanceClass: tc.sku, AllocatedStorage: 128, EngineVersion: "16"})

		got, err := m.GetConfiguration(ctx, "srv", tc.name)
		requireNoError(t, err)

		if got.Value != tc.want || got.DefaultValue != tc.want || got.Source != "system-default" {
			t.Errorf("%s %s = %+v, want %s", tc.sku, tc.name, got, tc.want)
		}
	}

	// A parameter is listed only for the versions that have it.
	old := parameterServer(t, rdsdriver.InstanceConfig{EngineVersion: "11"})
	if _, err := old.GetConfiguration(ctx, "srv", "hash_mem_multiplier"); !cerrors.IsNotFound(err) {
		t.Errorf("hash_mem_multiplier on version 11 = %v, want NotFound", err)
	}
}

func TestStaticParameterWaitsForRestart(t *testing.T) {
	ctx := context.Background()
	m := parameterServer(t, rdsdriver.InstanceConfig{EngineVersion: "16"})

	set := func(name, value string) *rdsdriver.Configuration {
		t.Helper()

		out, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "srv", Name: name, Value: value})
		requireNoError(t, err)

		return out
	}

	assertEqual(t, false, set("work_mem", "8192").IsConfigPendingRestart)
	assertEqual(t, false, set("max_connections", "50").IsConfigPendingRestart) // unchanged
	assertEqual(t, true, set("max_connections", "100").IsConfigPendingRestart)

	requireNoError(t, m.RebootInstance(ctx, "srv"))

	got, err := m.GetConfiguration(ctx, "srv", "max_connections")
	requireNoError(t, err)
	assertEqual(t, false, got.IsConfigPendingRestart)
	assertEqual(t, "user-override", got.Source)

	assertEqual(t, "system-default", set("max_connections", "50").Source)
	requireNoError(t, m.StopInstance(ctx, "srv"))
	requireNoError(t, m.StartInstance(ctx, "srv"))

	got, err = m.GetConfiguration(ctx, "srv", "max_connections")
	requireNoError(t, err)
	assertEqual(t, false, got.IsConfigPendingRestart)
}

// TestOlderSnapshotConfiguration restores a parameter written before the typed
// catalog: lower-case name, type String.
func TestOlderSnapshotConfiguration(t *testing.T) {
	ctx := context.Background()
	src := parameterServer(t, rdsdriver.InstanceConfig{EngineVersion: "16"})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	var snap map[string]json.RawMessage
	requireNoError(t, json.Unmarshal(data.State, &snap))

	snap["configurations"] = json.RawMessage(`{"srv/timezone":{"Server":"srv","Name":"timezone","Value":"Asia/Tokyo",` +
		`"Source":"user-override","DataType":"String","DefaultValue":"UTC"}}`)

	data.State, err = json.Marshal(snap)
	requireNoError(t, err)

	m := newTestMock()
	requireNoError(t, m.Restore(ctx, data))

	got, err := m.GetConfiguration(ctx, "srv", "TimeZone")
	requireNoError(t, err)
	assertEqual(t, "Asia/Tokyo", got.Value)
	assertEqual(t, "TimeZone", got.Name)
	assertEqual(t, true, strings.Contains(got.DocumentationLink, "/docs/16/"))
	assertEqual(t, "user-override", got.Source)
}
