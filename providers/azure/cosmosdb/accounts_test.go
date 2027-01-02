package cosmosdb

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestAccountOwnership(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	home := scope.Scope{Subscription: "s1", ResourceGroup: "rg"}

	m.SetTableAttributes("acct", driver.AccountAttributes{Subscription: "s1", ResourceGroup: "RG"})
	m.SetTableAttributes("old", driver.AccountAttributes{ResourceGroup: "rg"})

	for _, name := range []string{"acct", "old", "free"} {
		if err := m.CheckAccountName(ctx, name, home); err != nil {
			t.Errorf("name %s: %v", name, err)
		}

		if err := m.CheckAccountScope(ctx, name, home); err != nil {
			t.Errorf("scope of %s: %v", name, err)
		}
	}

	taken := "Dns record for acct under zone Document is already taken. Please use a different name for the account."

	for _, other := range []scope.Scope{{Subscription: "s2", ResourceGroup: "rg"}, {Subscription: "s1", ResourceGroup: "rg2"}} {
		drivertest.RunRefusals(t, []drivertest.Refusal{
			{
				Name: "taken", Call: func() error { return m.CheckAccountName(ctx, "acct", other) },
				Reason: "BadRequest", Message: taken,
			},
		})

		if err := m.CheckAccountScope(ctx, "acct", other); !cerrors.IsNotFound(err) {
			t.Errorf("account in %v: err = %v, want not found", other, err)
		}
	}

	if err := m.CheckAccount("acct"); err != nil {
		t.Errorf("registered account: %v", err)
	}

	if err := m.CheckAccount("free"); !cerrors.IsNotFound(err) {
		t.Errorf("unregistered account: err = %v, want not found", err)
	}
}

func TestAccountReadsBackAzureDefaults(t *testing.T) {
	m := newTestMock()
	m.SetTableAttributes("acct", driver.AccountAttributes{ConsistencyPolicy: driver.ConsistencyPolicy{MaxStalenessPrefix: 7}})

	got, err := m.TableAttributes(context.Background(), "acct")
	if err != nil {
		t.Fatal(err)
	}

	policy := driver.ConsistencyPolicy{DefaultConsistencyLevel: "Session", MaxIntervalInSeconds: 5, MaxStalenessPrefix: 7}
	if got.Location != "eastus" || got.PublicNetworkAccess != "Enabled" || got.ConsistencyPolicy != policy {
		t.Errorf("defaults = %q %q %+v", got.Location, got.PublicNetworkAccess, got.ConsistencyPolicy)
	}

	backup := driver.BackupPolicy{
		Type: "Periodic", BackupIntervalInMinutes: 240,
		BackupRetentionIntervalInHours: 8, BackupStorageRedundancy: "Geo",
	}
	if got.BackupPolicy != backup || got.MinimalTLSVersion != "Tls12" {
		t.Errorf("backup/TLS defaults = %+v %q", got.BackupPolicy, got.MinimalTLSVersion)
	}
}

// TestAccountKeepsSetBackupAndTLS asserts values an account did set are read
// back unchanged: the defaults fill only what is missing, and a Continuous
// policy gains no periodic settings.
func TestAccountKeepsSetBackupAndTLS(t *testing.T) {
	m := newTestMock()
	m.SetTableAttributes("periodic", driver.AccountAttributes{
		BackupPolicy:      driver.BackupPolicy{Type: "Periodic", BackupIntervalInMinutes: 60},
		MinimalTLSVersion: "Tls11",
	})
	m.SetTableAttributes("continuous", driver.AccountAttributes{
		BackupPolicy: driver.BackupPolicy{Type: "Continuous", ContinuousTier: "Continuous7Days"},
	})

	got, err := m.TableAttributes(context.Background(), "periodic")
	if err != nil {
		t.Fatal(err)
	}

	backup := driver.BackupPolicy{
		Type: "Periodic", BackupIntervalInMinutes: 60,
		BackupRetentionIntervalInHours: 8, BackupStorageRedundancy: "Geo",
	}
	if got.BackupPolicy != backup || got.MinimalTLSVersion != "Tls11" {
		t.Errorf("set values = %+v %q", got.BackupPolicy, got.MinimalTLSVersion)
	}

	got, err = m.TableAttributes(context.Background(), "continuous")
	if err != nil {
		t.Fatal(err)
	}

	if want := (driver.BackupPolicy{Type: "Continuous", ContinuousTier: "Continuous7Days"}); got.BackupPolicy != want {
		t.Errorf("continuous policy = %+v, want %+v", got.BackupPolicy, want)
	}
}

func TestRegenerateAccountKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetTableAttributes("acct", driver.AccountAttributes{})

	for _, kind := range []string{"primary", "PRIMARY", "primaryReadonly"} {
		if err := m.RegenerateAccountKey(ctx, "acct", kind); err != nil {
			t.Fatal(err)
		}
	}

	got, _ := m.TableAttributes(ctx, "acct")
	if v := got.KeyVersions; v["primary"] != 2 || v["primary-readonly"] != 1 || len(v) != 2 {
		t.Errorf("key versions = %v", v)
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{{
		Name: "unknown kind", Call: func() error { return m.RegenerateAccountKey(ctx, "acct", "third") },
		Reason: "BadRequest", Message: "Invalid keyKind 'third'. Valid values are primary, secondary, primaryReadonly and secondaryReadonly.",
	}})
}

func TestResourceIDRefusals(t *testing.T) {
	meta := newTestMock().Meta()

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "no database id", Call: func() error { return meta.CheckDatabaseID("") },
			Message: "database id required",
		},
		{
			Name: "no container id", Call: func() error { return meta.CheckContainerID("") },
			Message: "container id required",
		},
		{
			Name: "slash", Call: func() error { return meta.CheckDatabaseID("a/b") },
			Message: invalidResourceIDMessage,
		},
		{
			Name: "too long", Call: func() error { return meta.CheckContainerID(strings.Repeat("x", 256)) },
			Message: invalidResourceIDMessage,
		},
		{
			Name: "trailing space", Call: func() error { return meta.CheckDatabaseID("trail ") },
			Message: invalidResourceIDMessage,
		},
		{
			Name: "tab", Call: func() error { return meta.CheckContainerID("a\tb") },
			Message: invalidResourceIDMessage,
		},
		{
			Name: "no body id", Call: func() error { return meta.CheckResourceNames("", "db") },
			Message: "properties.resource.id is required",
		},
		{
			Name: "bad body id", Call: func() error { return meta.CheckResourceNames("a?b", "db") },
			Reason: "BadRequest", Message: invalidResourceIDMessage,
		},
		{
			Name: "bad path name", Call: func() error { return meta.CheckResourceNames("db", "a#b") },
			Reason: "BadRequest", Message: invalidResourceIDMessage,
		},
		{
			Name: "no throughput", Call: func() error { return meta.CheckThroughput(nil) },
			Message: "properties.resource is required",
		},
		{
			Name: "empty throughput", Call: func() error { return meta.CheckThroughput(&driver.CosmosOffer{}) },
			Message: "either throughput or autoscaleSettings.maxThroughput is required",
		},
		{
			Name: "other script id", Call: func() error { return meta.CheckScriptID("a", "b") },
			Message: "The id in the body must match the id in the request URI.",
		},
		{
			Name: "no script", Call: func() error { return meta.CheckScriptResource(nil, "a") },
			Message: "properties.resource is required",
		},
		{
			Name: "other script name", Call: func() error { return meta.CheckScriptResource(&driver.CosmosScript{ID: "b"}, "a") },
			Message: "properties.resource.id must match the resource name a",
		},
	})

	if err := meta.CheckDatabaseID(strings.Repeat("é", 255)); err != nil {
		t.Errorf("255 characters: %v", err)
	}
}

func TestDatabaseAndOfferLookups(t *testing.T) {
	meta := newTestMock().Meta()

	if err := meta.DatabaseMissing("db"); meta.DatabaseExists("db") || !cerrors.IsNotFound(err) {
		t.Errorf("missing database: err = %v", err)
	}

	if err := meta.CheckOffer("db"); !cerrors.IsNotFound(err) {
		t.Errorf("missing offer: err = %v", err)
	}

	if !meta.RegisterDatabase("db") || meta.RegisterDatabase("db") {
		t.Error("the second registration must report a taken name")
	}

	if err := meta.DatabaseTaken("db"); !cerrors.IsAlreadyExists(err) {
		t.Errorf("taken database: err = %v", err)
	}

	meta.SetOffer("db", driver.CosmosOffer{Throughput: 400})

	if !meta.DatabaseExists("db") {
		t.Error("the registered database is missing")
	}

	if err := meta.CheckOffer("db"); err != nil {
		t.Error(err)
	}
}

func TestDocumentChecks(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for name, key := range map[string]string{"c": "pk", "byid": "id"} {
		if err := m.CreateTable(ctx, driver.TableConfig{Name: name, PartitionKey: key}); err != nil {
			t.Fatal(err)
		}
	}

	a, one := "a", "1"
	mismatch := "PartitionKey extracted from document doesn't match the one specified in the header"

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "no id", Call: func() error { return m.CheckNewDocument("c", map[string]any{}, nil) },
			Message: "item must contain an id field",
		},
		{
			Name: "other key", Call: func() error { return m.CheckNewDocument("c", map[string]any{"id": "1", "pk": "b"}, &a) },
			Message: mismatch,
		},
		{
			Name: "other id as key", Call: func() error { return m.CheckNewDocument("byid", map[string]any{"id": "1"}, &a) },
			Message: mismatch,
		},
		{
			Name: "moved", Call: func() error { return m.CheckReplacement("c", map[string]any{"pk": "b"}, "a") },
			Message: "Partition key provided either doesn't correspond to definition in the collection " +
				"or doesn't match partition key field values specified in the document.",
		},
		{
			Name: "too large", Call: func() error { return m.CheckDocumentSize(driver.CosmosMaxDocumentBytes + 1) },
			Reason: driver.CosmosDocumentTooLarge, Message: "Request size is too large",
		},
	})

	accepted := map[string]error{
		"no header":          m.CheckNewDocument("c", map[string]any{"id": "1", "pk": "b"}, nil),
		"no key in the body": m.CheckNewDocument("c", map[string]any{"id": "1"}, &a),
		"same id as key":     m.CheckNewDocument("byid", map[string]any{"id": 1}, &one),
		"replace by id":      m.CheckReplacement("byid", map[string]any{"id": "2"}, "a"),
		"largest document":   m.CheckDocumentSize(driver.CosmosMaxDocumentBytes),
	}
	for name, err := range accepted {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	if err := m.CheckNewDocument("ghost", map[string]any{"id": "1"}, nil); !cerrors.IsNotFound(err) {
		t.Errorf("missing container: err = %v", err)
	}
}
