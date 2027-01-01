package cloudsql_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	sqladmin "google.golang.org/api/sqladmin/v1"

	"github.com/stackshy/cloudemu/v2/config"
)

func mustCreateInstance(t *testing.T, svc *sqladmin.Service, project, name string) {
	t.Helper()

	_, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name:            name,
		DatabaseVersion: "POSTGRES_15",
		Region:          "us-central1",
		Settings:        &sqladmin.Settings{Tier: "db-custom-2-8192", DataDiskSizeGb: 50},
	}).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Instances.Insert %q: %v", name, err)
	}
}

func TestSDKCloudSQLDatabases(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")

	if _, err := svc.Databases.Insert(project, "pg", &sqladmin.Database{
		Name: "appdb", Charset: "UTF8", Collation: "en_US.UTF8",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Databases.Insert: %v", err)
	}

	got, err := svc.Databases.Get(project, "pg", "appdb").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Databases.Get: %v", err)
	}

	if got.Charset != "UTF8" {
		t.Fatalf("charset: got %q, want UTF8", got.Charset)
	}

	list, err := svc.Databases.List(project, "pg").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Databases.List: %v", err)
	}

	if len(list.Items) != 1 {
		t.Fatalf("got %d databases, want 1", len(list.Items))
	}

	if _, err := svc.Databases.Delete(project, "pg", "appdb").Context(ctx).Do(); err != nil {
		t.Fatalf("Databases.Delete: %v", err)
	}

	if _, err := svc.Databases.Get(project, "pg", "appdb").Context(ctx).Do(); err == nil {
		t.Fatal("expected error after database delete")
	}
}

func TestSDKCloudSQLUsers(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")

	if _, err := svc.Users.Insert(project, "pg", &sqladmin.User{
		Name: "appuser", Host: "%",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Insert: %v", err)
	}

	got, err := svc.Users.Get(project, "pg", "appuser").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Users.Get: %v", err)
	}

	if got.Name != "appuser" {
		t.Fatalf("name: got %q, want appuser", got.Name)
	}

	list, err := svc.Users.List(project, "pg").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Users.List: %v", err)
	}

	if len(list.Items) != 1 {
		t.Fatalf("got %d users, want 1", len(list.Items))
	}

	// Update the user's password (Cloud SQL users.update).
	if _, err := svc.Users.Update(project, "pg", &sqladmin.User{
		Name: "appuser", Host: "%", Password: "newpass",
	}).Name("appuser").Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Update: %v", err)
	}

	if _, err := svc.Users.Delete(project, "pg").Name("appuser").Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Delete: %v", err)
	}

	if _, err := svc.Users.Get(project, "pg", "appuser").Context(ctx).Do(); err == nil {
		t.Fatal("expected error after user delete")
	}
}

func TestSDKCloudSQLSslCerts(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")

	resp, err := svc.SslCerts.Insert(project, "pg", &sqladmin.SslCertsInsertRequest{
		CommonName: "client-1",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SslCerts.Insert: %v", err)
	}

	if resp.ClientCert == nil || resp.ClientCert.CertInfo == nil || resp.ClientCert.CertInfo.Sha1Fingerprint == "" {
		t.Fatalf("expected client cert with fingerprint, got %+v", resp.ClientCert)
	}

	fp := resp.ClientCert.CertInfo.Sha1Fingerprint

	got, err := svc.SslCerts.Get(project, "pg", fp).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SslCerts.Get: %v", err)
	}

	if got.CommonName != "client-1" {
		t.Fatalf("commonName: got %q, want client-1", got.CommonName)
	}

	list, err := svc.SslCerts.List(project, "pg").Context(ctx).Do()
	if err != nil {
		t.Fatalf("SslCerts.List: %v", err)
	}

	if len(list.Items) != 1 {
		t.Fatalf("got %d certs, want 1", len(list.Items))
	}

	if _, err := svc.SslCerts.Delete(project, "pg", fp).Context(ctx).Do(); err != nil {
		t.Fatalf("SslCerts.Delete: %v", err)
	}
}

func TestSDKCloudSQLInstanceActions(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")

	// Clone produces an independent instance.
	if _, err := svc.Instances.Clone(project, "pg", &sqladmin.InstancesCloneRequest{
		CloneContext: &sqladmin.CloneContext{DestinationInstanceName: "pg-clone"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.Clone: %v", err)
	}

	if _, err := svc.Instances.Get(project, "pg-clone").Context(ctx).Do(); err != nil {
		t.Fatalf("Get clone: %v", err)
	}

	// A read replica is created via a normal insert with masterInstanceName.
	if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name:               "pg-replica",
		DatabaseVersion:    "POSTGRES_15",
		Region:             "us-central1",
		MasterInstanceName: "pg",
		Settings:           &sqladmin.Settings{Tier: "db-custom-2-8192"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("replica Insert: %v", err)
	}

	// The primary now lists the replica; the replica records its master.
	primary, err := svc.Instances.Get(project, "pg").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get primary: %v", err)
	}

	if len(primary.ReplicaNames) != 1 || primary.ReplicaNames[0] != "pg-replica" {
		t.Fatalf("primary replicaNames = %v, want [pg-replica]", primary.ReplicaNames)
	}

	// Replica lifecycle actions require an actual replica.
	if _, err := svc.Instances.StopReplica(project, "pg-replica").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.StopReplica: %v", err)
	}

	if _, err := svc.Instances.StartReplica(project, "pg-replica").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.StartReplica: %v", err)
	}

	// Replica ops on a non-replica are rejected.
	if _, err := svc.Instances.PromoteReplica(project, "pg-clone").Context(ctx).Do(); err == nil {
		t.Fatal("PromoteReplica on a non-replica: expected error")
	}

	// Promote detaches the replica from its master.
	if _, err := svc.Instances.PromoteReplica(project, "pg-replica").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.PromoteReplica: %v", err)
	}

	promoted, err := svc.Instances.Get(project, "pg-replica").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get promoted: %v", err)
	}

	if promoted.MasterInstanceName != "" {
		t.Fatalf("promoted replica still has master %q", promoted.MasterInstanceName)
	}
}

func TestSDKCloudSQLTiersAndFlags(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	tiers, err := svc.Tiers.List(project).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Tiers.List: %v", err)
	}

	if len(tiers.Items) == 0 {
		t.Fatal("expected a non-empty tier catalog")
	}

	if tiers.Items[0].Tier == "" || tiers.Items[0].RAM == 0 {
		t.Fatalf("tier not populated: %+v", tiers.Items[0])
	}

	flags, err := svc.Flags.List().Context(ctx).Do()
	if err != nil {
		t.Fatalf("Flags.List: %v", err)
	}

	if len(flags.Items) == 0 {
		t.Fatal("expected a non-empty flag catalog")
	}

	var sawMaxConns bool
	for _, f := range flags.Items {
		if f.Name == "max_connections" {
			sawMaxConns = true
		}
	}

	if !sawMaxConns {
		t.Error("expected max_connections in the flag catalog")
	}
}

func TestSDKCloudSQLErrorPaths(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	// Operations on a nonexistent instance surface errors (handler writeErr).
	if _, err := svc.Instances.Delete(project, "ghost").Context(ctx).Do(); err == nil {
		t.Error("Delete missing instance: expected error")
	}

	if _, err := svc.Instances.Restart(project, "ghost").Context(ctx).Do(); err == nil {
		t.Error("Restart missing instance: expected error")
	}

	if _, err := svc.Instances.Get(project, "ghost").Context(ctx).Do(); err == nil {
		t.Error("Get missing instance: expected error")
	}

	if _, err := svc.Users.List(project, "ghost").Context(ctx).Do(); err == nil {
		t.Error("Users.List on missing instance: expected error")
	}

	if _, err := svc.Databases.List(project, "ghost").Context(ctx).Do(); err == nil {
		t.Error("Databases.List on missing instance: expected error")
	}

	if _, err := svc.BackupRuns.Delete(project, "ghost", 12345).Context(ctx).Do(); err == nil {
		t.Error("BackupRuns.Delete on missing instance: expected error")
	}
}

// userAccounts lists an instance's users as name@host.
func userAccounts(t *testing.T, svc *sqladmin.Service, project, instance string) []string {
	t.Helper()

	list, err := svc.Users.List(project, instance).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Users.List: %v", err)
	}

	out := make([]string, 0, len(list.Items))
	for _, u := range list.Items {
		out = append(out, u.Name+"@"+u.Host)
	}

	return out
}

// TestSDKCloudSQLMySQLUsersAreKeyedByHost pins that 'alice'@'%' and
// 'alice'@'10.0.0.%' are two accounts and that a host nobody has matches none.
func TestSDKCloudSQLMySQLUsersAreKeyedByHost(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: "my", DatabaseVersion: "MYSQL_8_0", Region: "us-central1",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	for _, host := range []string{"%", "10.0.0.%", "10.0.0.0/255.255.255.0"} {
		if _, err := svc.Users.Insert(project, "my", &sqladmin.User{Name: "alice", Host: host}).Context(ctx).Do(); err != nil {
			t.Fatalf("Users.Insert alice@%s: %v", host, err)
		}

		got, err := svc.Users.Get(project, "my", "alice").Host(host).Context(ctx).Do()
		if err != nil || got.Host != host {
			t.Fatalf("Users.Get alice@%s = %+v, %v", host, got, err)
		}
	}

	// An omitted host is "%", which is taken.
	_, err := svc.Users.Insert(project, "my", &sqladmin.User{Name: "alice"}).Context(ctx).Do()
	wantAPIError(t, "duplicate alice@%", err, http.StatusConflict, "conflict")

	_, err = svc.Users.Get(project, "my", "alice").Host("wronghost").Context(ctx).Do()
	wantAPIError(t, "Get with a wrong host", err, http.StatusNotFound, "notFound")

	_, err = svc.Users.Update(project, "my", &sqladmin.User{Password: "x"}).Name("alice").Host("wronghost").Context(ctx).Do()
	wantAPIError(t, "Update with a wrong host", err, http.StatusNotFound, "notFound")

	_, err = svc.Users.Delete(project, "my").Name("alice").Host("wronghost").Context(ctx).Do()
	wantAPIError(t, "Delete with a wrong host", err, http.StatusNotFound, "notFound")

	if _, err := svc.Users.Update(project, "my", &sqladmin.User{Password: "x"}).Name("alice").Host("10.0.0.%").Context(ctx).Do(); err != nil {
		t.Fatalf("Update alice@10.0.0.%%: %v", err)
	}

	if _, err := svc.Users.Delete(project, "my").Name("alice").Host("10.0.0.%").Context(ctx).Do(); err != nil {
		t.Fatalf("Delete alice@10.0.0.%%: %v", err)
	}

	want := []string{"alice@%", "alice@10.0.0.0/255.255.255.0"}
	if got := userAccounts(t, svc, project, "my"); !slices.Equal(got, want) {
		t.Fatalf("users = %v, want %v", got, want)
	}
}

// TestSDKCloudSQLPostgresUsersIgnoreHost pins that host does not tell accounts
// apart on an engine without host accounts.
func TestSDKCloudSQLPostgresUsersIgnoreHost(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")

	if _, err := svc.Users.Insert(project, "pg", &sqladmin.User{Name: "bob"}).Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Insert: %v", err)
	}

	_, err := svc.Users.Insert(project, "pg", &sqladmin.User{Name: "bob", Host: "10.0.0.1"}).Context(ctx).Do()
	wantAPIError(t, "duplicate bob", err, http.StatusConflict, "conflict")

	if _, err := svc.Users.Delete(project, "pg").Name("bob").Host("10.0.0.1").Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Delete: %v", err)
	}
}

// TestSDKCloudSQLFailoverRules pins that only a REGIONAL instance fails over,
// and only for a request that carries its current settingsVersion.
func TestSDKCloudSQLFailoverRules(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	for name, availability := range map[string]string{"zonal": "ZONAL", "ha": "REGIONAL"} {
		if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
			Name: name, DatabaseVersion: "POSTGRES_16", Region: "us-central1",
			Settings: &sqladmin.Settings{AvailabilityType: availability},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Insert %s: %v", name, err)
		}
	}

	failover := func(name string, version int64) error {
		_, err := svc.Instances.Failover(project, name, &sqladmin.InstancesFailoverRequest{
			FailoverContext: &sqladmin.FailoverContext{SettingsVersion: version},
		}).Context(ctx).Do()

		return err
	}

	ha, err := svc.Instances.Get(project, "ha").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	current := ha.Settings.SettingsVersion

	requireAPIError(t, failover("zonal", current), http.StatusBadRequest, "REGIONAL")
	wantAPIError(t, "stale settingsVersion", failover("ha", current+998), http.StatusPreconditionFailed, "staleData")
	wantAPIError(t, "missing settingsVersion", failover("ha", 0), http.StatusPreconditionFailed, "staleData")

	// A bodyless failover POST is treated as {}, giving 412 rather than a JSON EOF error.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(svc.BasePath, "/")+"/v1/projects/"+project+"/instances/ha/failover", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("bodyless failover: %v", err)
	}
	defer resp.Body.Close()

	wantAPIError(t, "bodyless failover", googleapi.CheckResponse(resp), http.StatusPreconditionFailed, "staleData")

	if err := failover("ha", current); err != nil {
		t.Fatalf("failover of a REGIONAL instance: %v", err)
	}
}

// TestSDKCloudSQLSslCertInsertRules pins the full insert response and that a
// commonName is used once per instance.
func TestSDKCloudSQLSslCertInsertRules(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	svc, project := newSDKClient(t, config.WithClock(config.NewFakeClock(now)))
	ctx := context.Background()
	mustCreateInstance(t, svc, project, "pg")
	mustCreateInstance(t, svc, project, "pg2")

	insert := func(instance, name string) (*sqladmin.SslCertsInsertResponse, error) {
		return svc.SslCerts.Insert(project, instance, &sqladmin.SslCertsInsertRequest{CommonName: name}).Context(ctx).Do()
	}

	// An empty commonName fails validation before checking whether the instance
	// exists, matching the Go provider error order.
	_, err := insert("missing", "")
	requireAPIError(t, err, http.StatusBadRequest, "commonName is required")

	resp, err := insert("pg", "client")
	if err != nil {
		t.Fatalf("SslCerts.Insert: %v", err)
	}

	if ca := resp.ServerCaCert; ca == nil || ca.Cert == "" || ca.CreateTime == "" || ca.ExpirationTime == "" {
		t.Fatalf("serverCaCert = %+v, want a dated certificate", ca)
	}

	got, err := svc.SslCerts.Get(project, "pg", resp.ClientCert.CertInfo.Sha1Fingerprint).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SslCerts.Get: %v", err)
	}

	for what, cert := range map[string]*sqladmin.SslCert{"insert": resp.ClientCert.CertInfo, "get": got} {
		created, err := time.Parse(time.RFC3339, cert.CreateTime)
		if err != nil {
			t.Fatalf("%s: createTime: %v", what, err)
		}

		if !created.Equal(now) {
			t.Fatalf("%s: createTime = %v, want the clock's %v", what, created, now)
		}

		expires, err := time.Parse(time.RFC3339, cert.ExpirationTime)
		if err != nil || !expires.Equal(now.AddDate(10, 0, 0)) {
			t.Fatalf("%s: expirationTime = %v, %v, want ten years after %v", what, expires, err, now)
		}

		if !strings.HasSuffix(cert.SelfLink, "/projects/"+project+"/instances/pg/sslCerts/"+cert.Sha1Fingerprint) {
			t.Fatalf("%s: selfLink = %q", what, cert.SelfLink)
		}
	}

	_, err = insert("pg", "client")
	wantAPIError(t, "duplicate commonName", err, http.StatusConflict, "conflict")

	for instance, name := range map[string]string{"pg": "other", "pg2": "client"} {
		if _, err := insert(instance, name); err != nil {
			t.Fatalf("insert %q on %s: %v", name, instance, err)
		}
	}

	if _, err := svc.SslCerts.Delete(project, "pg", got.Sha1Fingerprint).Context(ctx).Do(); err != nil {
		t.Fatalf("SslCerts.Delete: %v", err)
	}

	if _, err := insert("pg", "client"); err != nil {
		t.Fatalf("commonName of a deleted certificate: %v", err)
	}
}
