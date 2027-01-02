package cloudsql_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
		{"family-name", sqladmin.DatabaseInstance{Name: "family-name", DatabaseVersion: "postgres", Region: "us-central1"}},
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

func wantAPIError(t *testing.T, what string, err error, code int, reason string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("%s: err = %v, want HTTP %d", what, err, code)
	}

	if len(gerr.Errors) == 0 || gerr.Errors[0].Reason != reason {
		t.Fatalf("%s: error.errors = %+v, want reason %q", what, gerr.Errors, reason)
	}
}

func TestSDKCloudSQLInstanceErrorReasons(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	insertParityInstance(t, svc, project, "dup")

	_, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: "dup", DatabaseVersion: "POSTGRES_15", Region: "us-central1",
	}).Context(ctx).Do()
	wantAPIError(t, "duplicate insert", err, http.StatusConflict, "instanceAlreadyExists")

	_, err = svc.Instances.Get(project, "missing").Context(ctx).Do()
	wantAPIError(t, "get missing", err, http.StatusNotFound, "instanceDoesNotExist")

	_, err = svc.Instances.Patch(project, "missing", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{Tier: "db-f1-micro"},
	}).Context(ctx).Do()
	wantAPIError(t, "patch missing", err, http.StatusNotFound, "instanceDoesNotExist")

	_, err = svc.Instances.Update(project, "dup", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{Tier: "db-f1-micro", SettingsVersion: 7},
	}).Context(ctx).Do()
	wantAPIError(t, "stale update", err, http.StatusPreconditionFailed, "staleData")
}

// TestSDKCloudSQLRejectedPatchChangesNothing: a patch that fails validation must
// not have started or stopped the instance first.
func TestSDKCloudSQLRejectedPatchChangesNothing(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	insertParityInstance(t, svc, project, "atomic")

	_, err := svc.Instances.Patch(project, "atomic", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{ActivationPolicy: "NEVER", Tier: "huge"},
	}).Context(ctx).Do()
	wantAPIError(t, "bad tier with NEVER", err, http.StatusBadRequest, "invalid")

	got, err := svc.Instances.Get(project, "atomic").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.State != "RUNNABLE" || got.Settings.Tier != "db-custom-2-7680" || got.Settings.SettingsVersion != 1 {
		t.Fatalf("after rejected patch state=%s tier=%s version=%d, want RUNNABLE db-custom-2-7680 1",
			got.State, got.Settings.Tier, got.Settings.SettingsVersion)
	}

	_, err = svc.Instances.Patch(project, "atomic", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{ActivationPolicy: "NEVER", SettingsVersion: 9},
	}).Context(ctx).Do()
	wantAPIError(t, "stale NEVER", err, http.StatusPreconditionFailed, "staleData")

	if _, err := svc.Instances.Patch(project, "atomic", &sqladmin.DatabaseInstance{
		Settings: &sqladmin.Settings{ActivationPolicy: "NEVER", SettingsVersion: 1},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	got, err = svc.Instances.Get(project, "atomic").Context(ctx).Do()
	if err != nil || got.State != "SUSPENDED" || got.Settings.SettingsVersion != 2 {
		t.Fatalf("after stop: %+v err=%v, want SUSPENDED version 2", got, err)
	}
}

// TestCloudSQLSettingsVersionAsJSONNumber: Google APIs accept an int64 as a
// JSON number as well as a string.
func TestCloudSQLSettingsVersionAsJSONNumber(t *testing.T) {
	svc, project := newSDKClient(t)

	insertParityInstance(t, svc, project, "num")

	url := strings.TrimSuffix(svc.BasePath, "/") + "/v1/projects/" + project + "/instances/num"

	patch := func(body string) int {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		return resp.StatusCode
	}

	if code := patch(`{"settings":{"tier":"db-f1-micro","settingsVersion":1}}`); code != http.StatusOK {
		t.Fatalf("numeric current settingsVersion: HTTP %d, want 200", code)
	}

	if code := patch(`{"settings":{"tier":"db-g1-small","settingsVersion":1}}`); code != http.StatusPreconditionFailed {
		t.Fatalf("numeric stale settingsVersion: HTTP %d, want 412", code)
	}

	if code := patch(`{"settings":{"tier":"db-g1-small","settingsVersion":"2"}}`); code != http.StatusOK {
		t.Fatalf("string settingsVersion: HTTP %d, want 200", code)
	}

	if code := patch(`{"settings":{"settingsVersion":"two"}}`); code != http.StatusBadRequest {
		t.Fatalf("non-numeric settingsVersion: HTTP %d, want 400", code)
	}
}

func TestSDKCloudSQLCloneValidatesName(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	insertParityInstance(t, svc, project, "src")

	for range 2 {
		if _, err := svc.Instances.Patch(project, "src", &sqladmin.DatabaseInstance{
			Settings: &sqladmin.Settings{Tier: "db-f1-micro"},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Patch: %v", err)
		}
	}

	_, err := svc.Instances.Clone(project, "src", &sqladmin.InstancesCloneRequest{
		CloneContext: &sqladmin.CloneContext{DestinationInstanceName: "Bad_Clone"},
	}).Context(ctx).Do()
	wantAPIError(t, "clone bad name", err, http.StatusBadRequest, "invalid")

	if _, err := svc.Instances.Clone(project, "src", &sqladmin.InstancesCloneRequest{
		CloneContext: &sqladmin.CloneContext{DestinationInstanceName: "good-clone"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("clone: %v", err)
	}

	got, err := svc.Instances.Get(project, "good-clone").Context(ctx).Do()
	if err != nil || got.Settings.SettingsVersion != 1 {
		t.Fatalf("clone settingsVersion = %+v err=%v, want 1", got, err)
	}
}

// TestSDKCloudSQLInsertDefaultsRegion pins Cloud SQL's documented default for an
// omitted region.
func TestSDKCloudSQLInsertDefaultsRegion(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: "defreg", DatabaseVersion: "POSTGRES_16",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	got, err := svc.Instances.Get(project, "defreg").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Region != "us-central1" || got.GceZone != "us-central1-a" || got.ConnectionName != project+":us-central1:defreg" {
		t.Fatalf("region = %q, gceZone = %q, connectionName = %q, want us-central1", got.Region, got.GceZone, got.ConnectionName)
	}
}
