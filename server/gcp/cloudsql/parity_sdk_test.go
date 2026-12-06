package cloudsql_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"google.golang.org/api/googleapi"
	sqladmin "google.golang.org/api/sqladmin/v1"
)

func insertParityInstance(t *testing.T, svc *sqladmin.Service, project, name string) {
	t.Helper()

	if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: name, DatabaseVersion: "POSTGRES_15", Region: "us-central1",
		Settings: &sqladmin.Settings{Tier: "db-custom-2-7680"},
	}).Context(context.Background()).Do(); err != nil {
		t.Fatalf("Insert %s: %v", name, err)
	}
}

func TestSDKCloudSQLInsertValidation(t *testing.T) {
	svc, project := newSDKClient(t)

	cases := []struct {
		name string
		inst sqladmin.DatabaseInstance
	}{
		{"bad-version", sqladmin.DatabaseInstance{Name: "bad-version", DatabaseVersion: "FOO", Region: "us-central1"}},
		{"BadName", sqladmin.DatabaseInstance{Name: "BadName", DatabaseVersion: "POSTGRES_15", Region: "us-central1"}},
		{"trailing-", sqladmin.DatabaseInstance{Name: "trailing-", DatabaseVersion: "POSTGRES_15", Region: "us-central1"}},
		{"bad-tier", sqladmin.DatabaseInstance{
			Name: "bad-tier", DatabaseVersion: "POSTGRES_15", Region: "us-central1",
			Settings: &sqladmin.Settings{Tier: "huge"},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Instances.Insert(project, &tc.inst).Context(context.Background()).Do()

			var gerr *googleapi.Error
			if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest {
				t.Fatalf("Insert err = %v, want HTTP 400", err)
			}

			if len(gerr.Errors) == 0 || gerr.Errors[0].Reason != "invalid" {
				t.Fatalf("error.errors = %+v, want reason invalid", gerr.Errors)
			}
		})
	}

	if _, err := svc.Instances.Get(project, "bad-version").Context(context.Background()).Do(); err == nil {
		t.Fatal("rejected instance must not exist")
	}
}

func TestSDKCloudSQLEtagAndSettingsVersion(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	insertParityInstance(t, svc, project, "ver")

	first, err := svc.Instances.Get(project, "ver").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if first.Etag == "" || first.Settings.SettingsVersion != 1 {
		t.Fatalf("etag=%q settingsVersion=%d, want non-empty etag and version 1", first.Etag, first.Settings.SettingsVersion)
	}

	if _, err := svc.Instances.Patch(project, "ver", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{Tier: "db-custom-4-15360"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	second, err := svc.Instances.Get(project, "ver").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if second.Settings.SettingsVersion != 2 || second.Etag == first.Etag {
		t.Fatalf("after patch version=%d etag changed=%v, want 2 and changed", second.Settings.SettingsVersion, second.Etag != first.Etag)
	}

	// A stale settingsVersion is rejected with 412 and changes nothing.
	_, err = svc.Instances.Update(project, "ver", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{Tier: "db-custom-2-7680", SettingsVersion: 1},
	}).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale update err = %v, want HTTP 412", err)
	}

	if _, err := svc.Instances.Update(project, "ver", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{Tier: "db-custom-2-7680", SettingsVersion: 2},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("current-version update: %v", err)
	}
}

func TestSDKCloudSQLConnectSettingsAndServerCas(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	insertParityInstance(t, svc, project, "conn")

	cs, err := svc.Connect.Get(project, "conn").Context(ctx).Do()
	if err != nil {
		t.Fatalf("connect.get: %v", err)
	}

	if cs.ServerCaCert == nil || cs.ServerCaCert.Cert == "" || cs.DatabaseVersion != "POSTGRES_15" || len(cs.IpAddresses) == 0 {
		t.Fatalf("connectSettings = %+v", cs)
	}

	cas, err := svc.Instances.ListServerCas(project, "conn").Context(ctx).Do()
	if err != nil {
		t.Fatalf("listServerCas: %v", err)
	}

	if len(cas.Certs) != 1 || cas.ActiveVersion == "" {
		t.Fatalf("listServerCas = %+v", cas)
	}

	if _, err := svc.Connect.Get(project, "missing").Context(ctx).Do(); err == nil {
		t.Fatal("connect.get on missing instance must fail")
	}
}
