package sql_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
)

// statusOf extracts the HTTP status from a typed ARM SDK error.
func statusOf(t *testing.T, err error) int {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("expected an azcore.ResponseError, got %T: %v", err, err)
	}

	return re.StatusCode
}

// The provider-level behavior is tested elsewhere; this verifies the ARM wire
// layer maps canonical errors to the right HTTP status (GCP has the equivalent
// TestSDKCloudSQLErrorPaths).
func TestSDKAzureSQLWireErrorMapping(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()

	// 404: server that doesn't exist.
	if _, err := cf.NewServersClient().Get(ctx, "rg-1", "ghost", nil); err == nil {
		t.Error("Get missing server: expected error")
	} else if got := statusOf(t, err); got != http.StatusNotFound {
		t.Errorf("Get missing server: status %d, want 404", got)
	}

	// 404: database on a server that doesn't exist.
	if _, err := cf.NewDatabasesClient().Get(ctx, "rg-1", "ghost", "db", nil); err == nil {
		t.Error("Get database on missing server: expected error")
	} else if got := statusOf(t, err); got != http.StatusNotFound {
		t.Errorf("Get database on missing server: status %d, want 404", got)
	}

	mustCreateSQLServer(t, cf)

	// 400: firewall rule with start > end.
	fw := cf.NewFirewallRulesClient()

	_, err := fw.CreateOrUpdate(ctx, "rg-1", "srv1", "bad", armsql.FirewallRule{
		Properties: &armsql.ServerFirewallRuleProperties{
			StartIPAddress: to.Ptr("10.0.0.9"),
			EndIPAddress:   to.Ptr("10.0.0.1"),
		},
	}, nil)
	if err == nil {
		t.Error("firewall rule with start > end: expected error")
	} else if got := statusOf(t, err); got != http.StatusBadRequest {
		t.Errorf("firewall start > end: status %d, want 400", got)
	}
}

func requireSDKError(t *testing.T, err error, code string) {
	t.Helper()

	if err == nil {
		t.Fatal("expected an error")
	}

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("expected an azcore.ResponseError, got %T: %v", err, err)
	}

	if re.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %v", re.StatusCode, err)
	}

	if re.ErrorCode != code {
		t.Fatalf("error code = %q, want %q: %v", re.ErrorCode, code, err)
	}
}

func TestSDKAzureSQLServerValidationErrors(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()

	tests := []struct {
		name     string
		server   armsql.Server
		wantCode string
	}{
		{
			"missing location",
			armsql.Server{
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("admin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
				},
			},
			"InvalidParameterValue",
		},
		{
			"missing administrator login",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
				},
			},
			"InvalidParameterValue",
		},
		{
			"missing administrator password",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin: to.Ptr("admin"),
				},
			},
			"InvalidParameterValue",
		},
		{
			"not Entra-only",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					Administrators: &armsql.ServerExternalAdministrator{
						AzureADOnlyAuthentication: to.Ptr(false),
					},
				},
			},
			"InvalidParameterValue",
		},
		{
			"Entra-only missing administrator",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					Administrators: &armsql.ServerExternalAdministrator{
						AzureADOnlyAuthentication: to.Ptr(true),
					},
				},
			},
			"MissingExternalAdministratorWithAadOnlyAuth",
		},
		{
			"Entra-only incomplete administrator",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					Administrators: &armsql.ServerExternalAdministrator{
						AzureADOnlyAuthentication: to.Ptr(true),
						Login:                     to.Ptr("admin@contoso.com"),
					},
				},
			},
			"InvalidExternalAdministratorSid",
		},
		{
			"supplied administrator missing login",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("admin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
					Administrators: &armsql.ServerExternalAdministrator{
						AdministratorType: to.Ptr(armsql.AdministratorTypeActiveDirectory),
						PrincipalType:     to.Ptr(armsql.PrincipalTypeUser),
						Sid:               to.Ptr("00000000-0000-0000-0000-000000000001"),
						TenantID:          to.Ptr("00000000-0000-0000-0000-0000000000ff"),
					},
				},
			},
			"InvalidExternalAdministratorLogin",
		},
		{
			"supplied administrator invalid principal type",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("admin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
					Administrators: &armsql.ServerExternalAdministrator{
						AdministratorType: to.Ptr(armsql.AdministratorTypeActiveDirectory),
						Login:             to.Ptr("admin@contoso.com"),
						PrincipalType:     to.Ptr(armsql.PrincipalType("Bogus")),
						Sid:               to.Ptr("00000000-0000-0000-0000-000000000001"),
						TenantID:          to.Ptr("00000000-0000-0000-0000-0000000000ff"),
					},
				},
			},
			"ExternalAdministratorPrincipalType",
		},
		{
			"external administrator matches SQL administrator",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("sqladmin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
					Administrators: &armsql.ServerExternalAdministrator{
						AdministratorType: to.Ptr(armsql.AdministratorTypeActiveDirectory),
						Login:             to.Ptr("SQLADMIN"),
						PrincipalType:     to.Ptr(armsql.PrincipalTypeUser),
						Sid:               to.Ptr("00000000-0000-0000-0000-000000000001"),
						TenantID:          to.Ptr("00000000-0000-0000-0000-0000000000ff"),
					},
				},
			},
			"ExternalAdministratorLoginSameAsSqlAdmin",
		},
		{
			"invalid TLS version",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("admin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
					MinimalTLSVersion:          to.Ptr("9"),
				},
			},
			"InvalidParameterValue",
		},
		{
			"invalid public network access",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:         to.Ptr("admin"),
					AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
					PublicNetworkAccess:        to.Ptr(armsql.ServerNetworkAccessFlag("zz")),
				},
			},
			"InvalidParameterValue",
		},
		{
			"invalid outbound network access",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:            to.Ptr("admin"),
					AdministratorLoginPassword:    to.Ptr("Sup3rs3cret!"),
					RestrictOutboundNetworkAccess: to.Ptr(armsql.ServerNetworkAccessFlag("maybe")),
				},
			},
			"InvalidParameterValue",
		},
		{
			"primary identity not attached",
			armsql.Server{
				Location: to.Ptr("eastus"),
				Properties: &armsql.ServerProperties{
					AdministratorLogin:            to.Ptr("admin"),
					AdministratorLoginPassword:    to.Ptr("Sup3rs3cret!"),
					PrimaryUserAssignedIdentityID: to.Ptr(testUserIdentity),
				},
			},
			"InvalidPrimaryIdentityId",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			poller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "bad-server", tt.server, nil)
			if err == nil {
				_, err = poller.PollUntilDone(ctx, nil)
			}

			requireSDKError(t, err, tt.wantCode)
		})
	}
}

func TestSDKAzureSQLDatabaseValidationErrors(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	sc := cf.NewServersClient()
	dbs := cf.NewDatabasesClient()

	srvPoller, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "srv1", armsql.Server{
		Location: to.Ptr("eastus"),
		Properties: &armsql.ServerProperties{
			AdministratorLogin:         to.Ptr("admin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("server BeginCreateOrUpdate: %v", err)
	}

	if _, err := srvPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("server PollUntilDone: %v", err)
	}

	tests := []struct {
		name     string
		database armsql.Database
		wantCode string
	}{
		{
			"invalid SKU",
			armsql.Database{Location: to.Ptr("eastus"), SKU: &armsql.SKU{Name: to.Ptr("Bogus_9")}},
			"InvalidSkuName",
		},
		{
			"invalid split vCore family",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("GP_Bogus"), Capacity: to.Ptr(int32(2))},
			},
			"InvalidSkuName",
		},
		{
			"invalid embedded vCore family",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("GP_Bogus_2")},
			},
			"InvalidSkuName",
		},
		{
			"invalid embedded vCore segment count",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("GP_Gen5_Bogus_2")},
			},
			"InvalidSkuName",
		},
		{
			"invalid data warehouse capacity",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("DW1c")},
			},
			"InvalidSkuName",
		},
		{
			"unsupported data warehouse capacity",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("DW101c")},
			},
			"InvalidSkuName",
		},
		{
			"data warehouse without c suffix",
			armsql.Database{
				Location: to.Ptr("eastus"),
				SKU:      &armsql.SKU{Name: to.Ptr("DW100")},
			},
			"InvalidSkuName",
		},
		{
			"invalid create mode",
			armsql.Database{
				Location:   to.Ptr("eastus"),
				Properties: &armsql.DatabaseProperties{CreateMode: to.Ptr(armsql.CreateMode("Bogus"))},
			},
			"InvalidParameterValue",
		},
		{
			"invalid read scale",
			armsql.Database{
				Location:   to.Ptr("eastus"),
				Properties: &armsql.DatabaseProperties{ReadScale: to.Ptr(armsql.DatabaseReadScale("maybe"))},
			},
			"InvalidParameterValue",
		},
		{
			"invalid identity type",
			armsql.Database{
				Location: to.Ptr("eastus"),
				Identity: &armsql.DatabaseIdentity{Type: to.Ptr(armsql.DatabaseIdentityType("SystemAssigned"))},
			},
			"InvalidParameterValue",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "bad-db", tt.database, nil)
			if err == nil {
				_, err = poller.PollUntilDone(ctx, nil)
			}

			requireSDKError(t, err, tt.wantCode)
		})
	}

	dbPoller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "appdb", armsql.Database{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("database BeginCreateOrUpdate: %v", err)
	}

	if _, err := dbPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("database PollUntilDone: %v", err)
	}

	t.Run("invalid create mode on PATCH", func(t *testing.T) {
		poller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "appdb", armsql.DatabaseUpdate{
			Properties: &armsql.DatabaseUpdateProperties{
				CreateMode: to.Ptr(armsql.CreateMode("Bogus")),
			},
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		requireSDKError(t, err, "InvalidParameterValue")
	})

	t.Run("invalid TDE state", func(t *testing.T) {
		_, err := cf.NewTransparentDataEncryptionsClient().CreateOrUpdate(
			ctx,
			"rg-1",
			"srv1",
			"appdb",
			armsql.TransparentDataEncryptionNameCurrent,
			armsql.LogicalDatabaseTransparentDataEncryption{
				Properties: &armsql.TransparentDataEncryptionProperties{
					State: to.Ptr(armsql.TransparentDataEncryptionState("Banana")),
				},
			},
			nil,
		)

		requireSDKError(t, err, "InvalidTransparentDataEncryptionUpdateRequest")
	})
}

// TestSDKAzureSQLDatabaseAcceptedSKUForms covers service objectives whose
// capacity is not embedded in sku.name. ElasticPool databases belong to a
// valid elastic pool, while split-capacity vCore names carry capacity in the
// separate sku.capacity field.
func TestSDKAzureSQLDatabaseAcceptedSKUForms(t *testing.T) {
	cf := newFactory(t)
	ctx := context.Background()
	mustCreateSQLServer(t, cf)

	ep := cf.NewElasticPoolsClient()
	createPool(ctx, t, ep, "pool1", &armsql.SKU{
		Name:     to.Ptr("GP_Gen5"),
		Capacity: to.Ptr(int32(4)),
	})

	dbs := cf.NewDatabasesClient()

	t.Run("elastic pool objective on create and PATCH", func(t *testing.T) {
		poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "pooled", armsql.Database{
			Location: to.Ptr("eastus"),
			SKU:      &armsql.SKU{Name: to.Ptr("ElasticPool")},
			Properties: &armsql.DatabaseProperties{
				ElasticPoolID: to.Ptr("pool1"),
			},
		}, nil)
		if err != nil {
			t.Fatalf("BeginCreateOrUpdate pooled: %v", err)
		}

		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("PollUntilDone pooled create: %v", err)
		}

		created, err := dbs.Get(ctx, "rg-1", "srv1", "pooled", nil)
		if err != nil {
			t.Fatalf("Get pooled: %v", err)
		}

		if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
			*created.Database.SKU.Name != "ElasticPool" {
			t.Fatalf("created sku.name = %v, want ElasticPool", created.Database.SKU)
		}

		if created.Database.Properties == nil || created.Database.Properties.ElasticPoolID == nil ||
			*created.Database.Properties.ElasticPoolID != "pool1" {
			t.Fatalf("created elasticPoolId = %v, want pool1", created.Database.Properties)
		}

		updatePoller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "pooled", armsql.DatabaseUpdate{
			SKU: &armsql.SKU{Name: to.Ptr("ElasticPool")},
			Properties: &armsql.DatabaseUpdateProperties{
				ElasticPoolID: to.Ptr("pool1"),
			},
		}, nil)
		if err != nil {
			t.Fatalf("BeginUpdate pooled: %v", err)
		}

		if _, err := updatePoller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("PollUntilDone pooled update: %v", err)
		}

		updated, err := dbs.Get(ctx, "rg-1", "srv1", "pooled", nil)
		if err != nil {
			t.Fatalf("Get updated pooled: %v", err)
		}

		if updated.Database.SKU == nil || updated.Database.SKU.Name == nil ||
			*updated.Database.SKU.Name != "ElasticPool" {
			t.Fatalf("updated sku.name = %v, want ElasticPool", updated.Database.SKU)
		}

		if updated.Database.Properties == nil || updated.Database.Properties.ElasticPoolID == nil ||
			*updated.Database.Properties.ElasticPoolID != "pool1" {
			t.Fatalf("updated elasticPoolId = %v, want pool1", updated.Database.Properties)
		}
	})

	t.Run("split capacity vCore on create and PATCH", func(t *testing.T) {
		createDB(ctx, t, dbs, "srv1", "split-vcore", &armsql.SKU{
			Name:     to.Ptr("GP_Gen5"),
			Capacity: to.Ptr(int32(2)),
		})

		created, err := dbs.Get(ctx, "rg-1", "srv1", "split-vcore", nil)
		if err != nil {
			t.Fatalf("Get split-vcore: %v", err)
		}

		if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
			*created.Database.SKU.Name != "GP_Gen5" {
			t.Fatalf("created sku.name = %v, want GP_Gen5", created.Database.SKU)
		}

		if created.Database.SKU.Capacity == nil || *created.Database.SKU.Capacity != 2 {
			t.Fatalf("created sku.capacity = %v, want 2", created.Database.SKU)
		}

		if created.Database.SKU.Tier == nil || *created.Database.SKU.Tier != "GeneralPurpose" {
			t.Fatalf("created sku.tier = %v, want GeneralPurpose", created.Database.SKU)
		}

		poller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "split-vcore", armsql.DatabaseUpdate{
			SKU: &armsql.SKU{
				Name:     to.Ptr("BC_Gen5"),
				Capacity: to.Ptr(int32(4)),
			},
		}, nil)
		if err != nil {
			t.Fatalf("BeginUpdate split-vcore: %v", err)
		}

		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("PollUntilDone split-vcore: %v", err)
		}

		updated, err := dbs.Get(ctx, "rg-1", "srv1", "split-vcore", nil)
		if err != nil {
			t.Fatalf("Get updated split-vcore: %v", err)
		}

		if updated.Database.SKU == nil || updated.Database.SKU.Name == nil ||
			*updated.Database.SKU.Name != "BC_Gen5" {
			t.Fatalf("updated sku.name = %v, want BC_Gen5", updated.Database.SKU)
		}

		if updated.Database.SKU.Capacity == nil || *updated.Database.SKU.Capacity != 4 {
			t.Fatalf("updated sku.capacity = %v, want 4", updated.Database.SKU)
		}

		if updated.Database.SKU.Tier == nil || *updated.Database.SKU.Tier != "BusinessCritical" {
			t.Fatalf("updated sku.tier = %v, want BusinessCritical", updated.Database.SKU)
		}
	})

	t.Run("embedded serverless vCore on create", func(t *testing.T) {
		createDB(ctx, t, dbs, "srv1", "embedded-vcore", &armsql.SKU{
			Name: to.Ptr("GP_S_Gen5_2"),
		})

		created, err := dbs.Get(ctx, "rg-1", "srv1", "embedded-vcore", nil)
		if err != nil {
			t.Fatalf("Get embedded-vcore: %v", err)
		}

		if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
			*created.Database.SKU.Name != "GP_S_Gen5_2" {
			t.Fatalf("created sku.name = %v, want GP_S_Gen5_2", created.Database.SKU)
		}

		if created.Database.SKU.Capacity == nil || *created.Database.SKU.Capacity != 2 {
			t.Fatalf("created sku.capacity = %v, want 2", created.Database.SKU)
		}
	})

	t.Run("business critical M series on create", func(t *testing.T) {
		createDB(ctx, t, dbs, "srv1", "bc-m-series", &armsql.SKU{Name: to.Ptr("BC_M_8")})

		created, err := dbs.Get(ctx, "rg-1", "srv1", "bc-m-series", nil)
		if err != nil {
			t.Fatalf("Get bc-m-series: %v", err)
		}

		if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
			*created.Database.SKU.Name != "BC_M_8" {
			t.Fatalf("created sku.name = %v, want BC_M_8", created.Database.SKU)
		}

		assertSKU(t, created.Database.SKU, "BusinessCritical", "M", 8)
	})

	t.Run("tier-only vCore with separate family on create and PATCH", func(t *testing.T) {
		createDB(ctx, t, dbs, "srv1", "tier-only-vcore", &armsql.SKU{
			Name:     to.Ptr("GP"),
			Family:   to.Ptr("Gen5"),
			Capacity: to.Ptr(int32(2)),
		})

		created, err := dbs.Get(ctx, "rg-1", "srv1", "tier-only-vcore", nil)
		if err != nil {
			t.Fatalf("Get tier-only-vcore: %v", err)
		}

		if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
			*created.Database.SKU.Name != "GP" {
			t.Fatalf("created sku.name = %v, want GP", created.Database.SKU)
		}

		assertSKU(t, created.Database.SKU, "GeneralPurpose", "Gen5", 2)

		poller, err := dbs.BeginUpdate(ctx, "rg-1", "srv1", "tier-only-vcore", armsql.DatabaseUpdate{
			SKU: &armsql.SKU{
				Name:     to.Ptr("BC"),
				Family:   to.Ptr("Gen5"),
				Capacity: to.Ptr(int32(4)),
			},
		}, nil)
		if err != nil {
			t.Fatalf("BeginUpdate tier-only-vcore: %v", err)
		}

		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("PollUntilDone tier-only-vcore: %v", err)
		}

		updated, err := dbs.Get(ctx, "rg-1", "srv1", "tier-only-vcore", nil)
		if err != nil {
			t.Fatalf("Get updated tier-only-vcore: %v", err)
		}

		if updated.Database.SKU == nil || updated.Database.SKU.Name == nil ||
			*updated.Database.SKU.Name != "BC" {
			t.Fatalf("updated sku.name = %v, want BC", updated.Database.SKU)
		}

		assertSKU(t, updated.Database.SKU, "BusinessCritical", "Gen5", 4)
	})

	t.Run("case-insensitive and 8IM objectives on create", func(t *testing.T) {
		tests := []struct {
			dbName       string
			sku          string
			wantTier     string
			wantFamily   string
			wantCapacity int32
		}{
			{"lowercase-vcore", "gp_gen5_2", "GeneralPurpose", "Gen5", 2},
			{"lowercase-dtu", "s0", "Standard", "", 0},
			{"lowercase-bc-m", "bc_m_8", "BusinessCritical", "M", 8},
			{"hyperscale-8im", "HS_8IM_24", "Hyperscale", "8IM", 24},
			{"lowercase-hs-8im", "hs_8im_24", "Hyperscale", "8IM", 24},
		}

		for _, tc := range tests {
			t.Run(tc.dbName, func(t *testing.T) {
				createDB(ctx, t, dbs, "srv1", tc.dbName, &armsql.SKU{Name: to.Ptr(tc.sku)})

				created, err := dbs.Get(ctx, "rg-1", "srv1", tc.dbName, nil)
				if err != nil {
					t.Fatalf("Get %s: %v", tc.dbName, err)
				}

				if created.Database.SKU == nil || created.Database.SKU.Name == nil ||
					*created.Database.SKU.Name != tc.sku {
					t.Fatalf("sku.name = %v, want %s", created.Database.SKU, tc.sku)
				}

				if tc.wantFamily == "" {
					if created.Database.SKU.Tier == nil || *created.Database.SKU.Tier != tc.wantTier {
						t.Fatalf("sku.tier = %v, want %s", created.Database.SKU.Tier, tc.wantTier)
					}

					if created.Database.SKU.Family != nil {
						t.Fatalf("sku.family = %v, want unset", *created.Database.SKU.Family)
					}

					if created.Database.SKU.Capacity != nil {
						t.Fatalf("sku.capacity = %v, want unset", *created.Database.SKU.Capacity)
					}
				} else {
					assertSKU(t, created.Database.SKU, tc.wantTier, tc.wantFamily, tc.wantCapacity)
				}
			})
		}
	})
}
