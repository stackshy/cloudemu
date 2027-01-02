package sql_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

// TestSDKAzureSQLServerDefaults verifies a logical-server create that omits the
// network properties reads back Azure's documented defaults (minimalTlsVersion
// "1.2", publicNetworkAccess "Enabled", restrictOutboundNetworkAccess
// "Disabled"), so a real SDK/CLI/Terraform read does not drift.
func TestSDKAzureSQLServerDefaults(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()

	poller, err := cf.NewServersClient().BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			AdministratorLogin:         to.Ptr("admin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("server create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server poll: %v", err)
	}

	got, err := cf.NewServersClient().Get(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server get: %v", err)
	}
	p := got.Properties

	if p.MinimalTLSVersion == nil || *p.MinimalTLSVersion != "1.2" {
		t.Errorf("minimalTlsVersion = %v, want 1.2", ptr(p.MinimalTLSVersion))
	}
	if p.PublicNetworkAccess == nil || *p.PublicNetworkAccess != armsql.ServerNetworkAccessFlagEnabled {
		t.Errorf("publicNetworkAccess = %v, want Enabled", p.PublicNetworkAccess)
	}
	if p.RestrictOutboundNetworkAccess == nil || *p.RestrictOutboundNetworkAccess != armsql.ServerNetworkAccessFlagDisabled {
		t.Errorf("restrictOutboundNetworkAccess = %v, want Disabled", p.RestrictOutboundNetworkAccess)
	}
}

func TestSDKAzureSQLServerEntraOnlyAuthentication(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()

	poller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "entra-only", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			Administrators: &armsql.ServerExternalAdministrator{
				AdministratorType:         to.Ptr(armsql.AdministratorTypeActiveDirectory),
				AzureADOnlyAuthentication: to.Ptr(true),
				Login:                     to.Ptr("entra-admin@contoso.com"),
				PrincipalType:             to.Ptr(armsql.PrincipalTypeUser),
				Sid:                       to.Ptr("00000000-0000-0000-0000-000000000001"),
				TenantID:                  to.Ptr("00000000-0000-0000-0000-0000000000ff"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("server create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server poll: %v", err)
	}

	got, err := sc.Get(ctx, "rg-1", "entra-only", nil)
	if err != nil {
		t.Fatalf("server get: %v", err)
	}
	if got.Properties == nil || got.Properties.Administrators == nil ||
		got.Properties.Administrators.AzureADOnlyAuthentication == nil ||
		!*got.Properties.Administrators.AzureADOnlyAuthentication {
		t.Fatalf("administrators.azureADOnlyAuthentication = %v, want true", got.Properties)
	}
	if got.Properties.AdministratorLogin == nil || *got.Properties.AdministratorLogin == "" {
		t.Fatalf("administratorLogin = %v, want generated login", ptr(got.Properties.AdministratorLogin))
	}
	login := *got.Properties.AdministratorLogin
	admins := got.Properties.Administrators
	if admins.Login == nil || *admins.Login != "entra-admin@contoso.com" {
		t.Errorf("administrators.login = %v", ptr(admins.Login))
	}
	if admins.PrincipalType == nil || *admins.PrincipalType != armsql.PrincipalTypeUser {
		t.Errorf("administrators.principalType = %v, want User", admins.PrincipalType)
	}
	if admins.Sid == nil || *admins.Sid != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("administrators.sid = %v", ptr(admins.Sid))
	}
	if admins.TenantID == nil || *admins.TenantID != "00000000-0000-0000-0000-0000000000ff" {
		t.Errorf("administrators.tenantId = %v", ptr(admins.TenantID))
	}

	reread, err := sc.Get(ctx, "rg-1", "entra-only", nil)
	if err != nil {
		t.Fatalf("server reread: %v", err)
	}
	if reread.Properties.AdministratorLogin == nil ||
		*reread.Properties.AdministratorLogin != login {
		t.Errorf("administratorLogin changed across reads: first %q, second %v",
			login, ptr(reread.Properties.AdministratorLogin))
	}
}

func TestSDKAzureSQLServerAcceptsTerraformExternalAdministrator(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()

	poller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "terraform-sql", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			AdministratorLogin:         to.Ptr("admin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
			Administrators: &armsql.ServerExternalAdministrator{
				AdministratorType: to.Ptr(armsql.AdministratorTypeActiveDirectory),
				Login:             to.Ptr("entra-admin@contoso.com"),
				Sid:               to.Ptr("00000000-0000-0000-0000-000000000001"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("server create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server poll: %v", err)
	}

	got, err := sc.Get(ctx, "rg-1", "terraform-sql", nil)
	if err != nil {
		t.Fatalf("server get: %v", err)
	}
	admins := got.Properties.Administrators
	if admins == nil {
		t.Fatal("administrators = nil")
	}
	if admins.AdministratorType == nil ||
		*admins.AdministratorType != armsql.AdministratorTypeActiveDirectory {
		t.Errorf("administrators.administratorType = %v", admins.AdministratorType)
	}
	if admins.Login == nil || *admins.Login != "entra-admin@contoso.com" {
		t.Errorf("administrators.login = %v", ptr(admins.Login))
	}
	if admins.Sid == nil || *admins.Sid != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("administrators.sid = %v", ptr(admins.Sid))
	}
}

// TestSDKAzureSQLServerNetworkPropsRoundTrip verifies explicit network props
// survive create → get and that a PATCH updates only the fields it carries,
// leaving the others intact (ARM partial update semantics).
func TestSDKAzureSQLServerNetworkPropsRoundTrip(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()

	poller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			AdministratorLogin:         to.Ptr("admin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
			MinimalTLSVersion:          to.Ptr("1.1"),
			PublicNetworkAccess:        to.Ptr(armsql.ServerNetworkAccessFlagDisabled),
		},
	}, nil)
	if err != nil {
		t.Fatalf("server create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server poll: %v", err)
	}

	got, err := sc.Get(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server get: %v", err)
	}
	if got.Properties.MinimalTLSVersion == nil || *got.Properties.MinimalTLSVersion != "1.1" {
		t.Errorf("create: minimalTlsVersion = %v, want 1.1", ptr(got.Properties.MinimalTLSVersion))
	}
	if got.Properties.PublicNetworkAccess == nil || *got.Properties.PublicNetworkAccess != armsql.ServerNetworkAccessFlagDisabled {
		t.Errorf("create: publicNetworkAccess = %v, want Disabled", got.Properties.PublicNetworkAccess)
	}

	// PATCH only minimalTlsVersion; publicNetworkAccess must be preserved.
	pPoller, err := sc.BeginUpdate(ctx, "rg-1", "srv1", armsql.ServerUpdate{
		Properties: &armsql.ServerProperties{MinimalTLSVersion: to.Ptr("1.2")},
	}, nil)
	if err != nil {
		t.Fatalf("server patch: %v", err)
	}
	if _, err := pPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server patch poll: %v", err)
	}

	got, err = sc.Get(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server get after patch: %v", err)
	}
	if got.Properties.MinimalTLSVersion == nil || *got.Properties.MinimalTLSVersion != "1.2" {
		t.Errorf("patch: minimalTlsVersion = %v, want 1.2", ptr(got.Properties.MinimalTLSVersion))
	}
	if got.Properties.PublicNetworkAccess == nil || *got.Properties.PublicNetworkAccess != armsql.ServerNetworkAccessFlagDisabled {
		t.Errorf("patch: publicNetworkAccess = %v, want preserved Disabled", got.Properties.PublicNetworkAccess)
	}
}

// TestSDKAzureSQLDatabaseDefaults verifies a database create that omits
// collation/maxSize/backup redundancy/readScale reads back Azure's documented
// defaults, so azurerm_mssql_database does not drift on refresh.
func TestSDKAzureSQLDatabaseDefaults(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)
	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5_2"), Tier: to.Ptr("GeneralPurpose")},
	}, nil)
	if err != nil {
		t.Fatalf("db create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db poll: %v", err)
	}

	got, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("db get: %v", err)
	}
	p := got.Properties

	if p.Collation == nil || *p.Collation != "SQL_Latin1_General_CP1_CI_AS" {
		t.Errorf("collation = %v, want SQL_Latin1_General_CP1_CI_AS", ptr(p.Collation))
	}
	if p.MaxSizeBytes == nil || *p.MaxSizeBytes != 34359738368 {
		t.Errorf("maxSizeBytes = %v, want 34359738368", p.MaxSizeBytes)
	}
	if p.RequestedBackupStorageRedundancy == nil || *p.RequestedBackupStorageRedundancy != armsql.BackupStorageRedundancyGeo {
		t.Errorf("requestedBackupStorageRedundancy = %v, want Geo", p.RequestedBackupStorageRedundancy)
	}
	if p.CurrentBackupStorageRedundancy == nil || *p.CurrentBackupStorageRedundancy != armsql.BackupStorageRedundancyGeo {
		t.Errorf("currentBackupStorageRedundancy = %v, want Geo", p.CurrentBackupStorageRedundancy)
	}
	if p.ReadScale == nil || *p.ReadScale != armsql.DatabaseReadScaleDisabled {
		t.Errorf("readScale = %v, want Disabled", p.ReadScale)
	}
}

// TestSDKAzureSQLDatabasePropsRoundTrip verifies explicit maxSizeBytes / backup
// redundancy / readScale survive create → get, and that a PATCH changing only
// the SKU preserves them (ARM partial update), while a PATCH that carries a new
// maxSizeBytes updates it.
func TestSDKAzureSQLDatabasePropsRoundTrip(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)
	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	const customMax = int64(107374182400) // 100 GB

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
		SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5_2"), Tier: to.Ptr("GeneralPurpose")},
		Properties: &armsql.DatabaseProperties{
			MaxSizeBytes:                     to.Ptr(customMax),
			RequestedBackupStorageRedundancy: to.Ptr(armsql.BackupStorageRedundancyZone),
			ReadScale:                        to.Ptr(armsql.DatabaseReadScaleEnabled),
		},
	}, nil)
	if err != nil {
		t.Fatalf("db create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db poll: %v", err)
	}

	got, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("db get: %v", err)
	}
	if got.Properties.MaxSizeBytes == nil || *got.Properties.MaxSizeBytes != customMax {
		t.Errorf("create: maxSizeBytes = %v, want %d", got.Properties.MaxSizeBytes, customMax)
	}
	if got.Properties.RequestedBackupStorageRedundancy == nil ||
		*got.Properties.RequestedBackupStorageRedundancy != armsql.BackupStorageRedundancyZone {
		t.Errorf("create: backup redundancy = %v, want Zone", got.Properties.RequestedBackupStorageRedundancy)
	}

	// PATCH only the SKU: maxSizeBytes/backup/readScale must be preserved.
	pPoller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "appdb", armsql.DatabaseUpdate{
		SKU: &armsql.SKU{Name: to.Ptr("GP_Gen5_4"), Tier: to.Ptr("GeneralPurpose")},
	}, nil)
	if err != nil {
		t.Fatalf("db patch: %v", err)
	}
	if _, err := pPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db patch poll: %v", err)
	}

	got, err = dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("db get after patch: %v", err)
	}
	if got.SKU == nil || got.SKU.Name == nil || *got.SKU.Name != "GP_Gen5_4" {
		t.Errorf("patch: sku.name = %v, want GP_Gen5_4", got.SKU)
	}
	if got.Properties.MaxSizeBytes == nil || *got.Properties.MaxSizeBytes != customMax {
		t.Errorf("patch: maxSizeBytes = %v, want preserved %d", got.Properties.MaxSizeBytes, customMax)
	}
	if got.Properties.ReadScale == nil || *got.Properties.ReadScale != armsql.DatabaseReadScaleEnabled {
		t.Errorf("patch: readScale = %v, want preserved Enabled", got.Properties.ReadScale)
	}
}

const testUserIdentity = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.ManagedIdentity/userAssignedIdentities/id1"

// TestSDKAzureSQLServerIdentityRoundTrip verifies the managed identity of a
// server survives create → get, a PATCH and a PUT without one keep it, and type
// None removes it.
func TestSDKAzureSQLServerIdentityRoundTrip(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()

	put := func(identity *armsql.ResourceIdentity, primary *string) {
		t.Helper()

		poller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
			Location: to.Ptr("eastus"),
			Identity: identity,
			Properties: &armsql.ServerProperties{
				AdministratorLogin:            to.Ptr("admin"),
				AdministratorLoginPassword:    to.Ptr("Sup3rs3cret!"),
				PrimaryUserAssignedIdentityID: primary,
			},
		}, nil)
		if err != nil {
			t.Fatalf("server put: %v", err)
		}
		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("server put poll: %v", err)
		}
	}
	patch := func(update armsql.ServerUpdate) {
		t.Helper()

		poller, err := sc.BeginUpdate(ctx, "rg-1", "srv1", update, nil)
		if err != nil {
			t.Fatalf("server patch: %v", err)
		}
		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("server patch poll: %v", err)
		}
	}
	get := func() armsql.Server {
		t.Helper()

		got, err := sc.Get(ctx, "rg-1", "srv1", nil)
		if err != nil {
			t.Fatalf("server get: %v", err)
		}

		return got.Server
	}

	put(&armsql.ResourceIdentity{Type: to.Ptr(armsql.IdentityTypeSystemAssigned)}, nil)

	id := get().Identity
	if id == nil || id.Type == nil || *id.Type != armsql.IdentityTypeSystemAssigned || id.PrincipalID == nil || id.TenantID == nil {
		t.Fatalf("create: identity = %+v, want SystemAssigned with a principalId and a tenantId", id)
	}

	principal := *id.PrincipalID

	patch(armsql.ServerUpdate{Tags: map[string]*string{"env": to.Ptr("test")}})
	put(nil, nil)

	if id = get().Identity; id == nil || ptr(id.PrincipalID) != principal {
		t.Errorf("update without identity: identity = %+v, want principalId %s kept", id, principal)
	}

	patch(armsql.ServerUpdate{
		Identity: &armsql.ResourceIdentity{
			Type:                   to.Ptr(armsql.IdentityTypeUserAssigned),
			UserAssignedIdentities: map[string]*armsql.UserIdentity{testUserIdentity: {}},
		},
		Properties: &armsql.ServerProperties{PrimaryUserAssignedIdentityID: to.Ptr(testUserIdentity)},
	})

	srv := get()
	if srv.Identity == nil || srv.Identity.PrincipalID != nil || srv.Identity.UserAssignedIdentities[testUserIdentity] == nil ||
		srv.Identity.UserAssignedIdentities[testUserIdentity].ClientID == nil {
		t.Errorf("patch: identity = %+v, want only the user-assigned identity with its clientId", srv.Identity)
	}
	if got := ptr(srv.Properties.PrimaryUserAssignedIdentityID); got != testUserIdentity {
		t.Errorf("patch: primaryUserAssignedIdentityId = %s, want %s", got, testUserIdentity)
	}

	patch(armsql.ServerUpdate{Identity: &armsql.ResourceIdentity{Type: to.Ptr(armsql.IdentityTypeNone)}})

	if srv = get(); srv.Identity != nil || srv.Properties.PrimaryUserAssignedIdentityID != nil {
		t.Errorf("patch to None: identity = %+v, primary = %s, want neither",
			srv.Identity, ptr(srv.Properties.PrimaryUserAssignedIdentityID))
	}
}

// TestSDKAzureSQLDatabaseIdentityRoundTrip verifies the user-assigned identities
// of a database survive create → get, a PATCH of another field keeps them, and
// type None removes them.
func TestSDKAzureSQLDatabaseIdentityRoundTrip(t *testing.T) {
	cf := newFactory(t)
	mustCreateSQLServer(t, cf)
	ctx := context.Background()
	dbs := cf.NewDatabasesClient()

	poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
		Identity: &armsql.DatabaseIdentity{
			Type:                   to.Ptr(armsql.DatabaseIdentityTypeUserAssigned),
			UserAssignedIdentities: map[string]*armsql.DatabaseUserIdentity{testUserIdentity: {}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("db create: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db poll: %v", err)
	}

	patch := func(update armsql.DatabaseUpdate) *armsql.DatabaseIdentity {
		t.Helper()

		poller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "appdb", update, nil)
		if err != nil {
			t.Fatalf("db patch: %v", err)
		}
		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("db patch poll: %v", err)
		}

		got, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
		if err != nil {
			t.Fatalf("db get: %v", err)
		}

		return got.Identity
	}

	id := patch(armsql.DatabaseUpdate{Tags: map[string]*string{"env": to.Ptr("test")}})
	if id == nil || id.Type == nil || *id.Type != armsql.DatabaseIdentityTypeUserAssigned ||
		id.UserAssignedIdentities[testUserIdentity] == nil || id.UserAssignedIdentities[testUserIdentity].PrincipalID == nil {
		t.Errorf("identity = %+v, want the user-assigned identity with its principalId", id)
	}

	id = patch(armsql.DatabaseUpdate{Identity: &armsql.DatabaseIdentity{Type: to.Ptr(armsql.DatabaseIdentityTypeNone)}})
	if id != nil {
		t.Errorf("patch to None: identity = %+v, want none", id)
	}
}

// TestSDKAzureSQLIdentityRemovedWithNull removes one of two user-assigned
// identities the way Microsoft's example for Databases, Update does: armsql
// sends a nil value as null. A server may name only the one it removes.
func TestSDKAzureSQLIdentityRemovedWithNull(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()

	const other = testUserIdentity + "-to-delete"

	servers, dbs := cf.NewServersClient(), cf.NewDatabasesClient()

	serverPoller, err := servers.BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
		Location: to.Ptr("eastus"),
		Identity: &armsql.ResourceIdentity{
			Type:                   to.Ptr(armsql.IdentityTypeUserAssigned),
			UserAssignedIdentities: map[string]*armsql.UserIdentity{testUserIdentity: {}, other: {}},
		},
		Properties: &armsql.ServerProperties{
			AdministratorLogin: to.Ptr("admin"), AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("server create: %v", err)
	}
	if _, err = serverPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server create poll: %v", err)
	}

	dbPoller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
		Identity: &armsql.DatabaseIdentity{
			Type:                   to.Ptr(armsql.DatabaseIdentityTypeUserAssigned),
			UserAssignedIdentities: map[string]*armsql.DatabaseUserIdentity{testUserIdentity: {}, other: {}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("db create: %v", err)
	}
	if _, err = dbPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db create poll: %v", err)
	}

	serverPatch, err := servers.BeginUpdate(ctx, "rg-1", "srv1", armsql.ServerUpdate{Identity: &armsql.ResourceIdentity{
		Type:                   to.Ptr(armsql.IdentityTypeUserAssigned),
		UserAssignedIdentities: map[string]*armsql.UserIdentity{other: nil},
	}}, nil)
	if err != nil {
		t.Fatalf("server patch: %v", err)
	}
	if _, err = serverPatch.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server patch poll: %v", err)
	}

	dbPatch, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "appdb", armsql.DatabaseUpdate{Identity: &armsql.DatabaseIdentity{
		Type:                   to.Ptr(armsql.DatabaseIdentityTypeUserAssigned),
		UserAssignedIdentities: map[string]*armsql.DatabaseUserIdentity{testUserIdentity: {}, other: nil},
	}}, nil)
	if err != nil {
		t.Fatalf("db patch: %v", err)
	}
	if _, err = dbPatch.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("db patch poll: %v", err)
	}

	srv, err := servers.Get(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("server get: %v", err)
	}
	if got := srv.Identity.UserAssignedIdentities; len(got) != 1 || got[testUserIdentity] == nil || got[testUserIdentity].ClientID == nil {
		t.Errorf("server identities = %v, want only %s with its clientId", got, testUserIdentity)
	}

	db, err := dbs.Get(ctx, "rg-1", "srv1", "appdb", nil)
	if err != nil {
		t.Fatalf("db get: %v", err)
	}
	if got := db.Identity.UserAssignedIdentities; len(got) != 1 || got[testUserIdentity] == nil || got[testUserIdentity].ClientID == nil {
		t.Errorf("database identities = %v, want only %s with its clientId", got, testUserIdentity)
	}
}

func ptr(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
