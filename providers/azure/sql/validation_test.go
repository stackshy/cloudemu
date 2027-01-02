package sql

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func requireValidationError(t *testing.T, err error, reason string) {
	t.Helper()

	if err == nil {
		t.Fatal("expected a validation error")
	}

	if got := cerrors.GetCode(err); got != cerrors.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument: %v", got, err)
	}

	if got := cerrors.ReasonOf(err); got != reason {
		t.Fatalf("reason = %q, want %q: %v", got, reason, err)
	}
}

func TestCreateServerRejectsMissingFieldsAndInvalidEnums(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*rdsdriver.ClusterConfig)
	}{
		{"missing location", func(cfg *rdsdriver.ClusterConfig) { cfg.Location = "" }},
		{"missing administrator login", func(cfg *rdsdriver.ClusterConfig) { cfg.MasterUsername = "" }},
		{"missing administrator password", func(cfg *rdsdriver.ClusterConfig) { cfg.MasterUserPassword = "" }},
		{"invalid TLS version", func(cfg *rdsdriver.ClusterConfig) { cfg.MinimalTLSVersion = "9" }},
		{"invalid public network access", func(cfg *rdsdriver.ClusterConfig) { cfg.PublicNetworkAccess = "zz" }},
		{"invalid outbound access", func(cfg *rdsdriver.ClusterConfig) { cfg.RestrictOutboundNetworkAccess = "maybe" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			cfg := validServerConfig("srv")
			tt.mutate(&cfg)

			if _, err := m.CreateCluster(context.Background(), cfg); err == nil {
				t.Fatal("CreateCluster: expected an error")
			} else {
				requireValidationError(t, err, reasonInvalidParameterValue)
			}

			servers, err := m.DescribeClusters(context.Background(), nil)
			requireNoError(t, err)
			assertEqual(t, 0, len(servers))
		})
	}
}

func TestCreateServerAcceptsSupportedEnums(t *testing.T) {
	tests := []struct {
		name     string
		tls      string
		public   string
		outbound string
	}{
		{"TLS None", "None", "Enabled", "Disabled"},
		{"TLS 1.0", "1.0", "Enabled", "Disabled"},
		{"TLS 1.1", "1.1", "Enabled", "Disabled"},
		{"TLS 1.2", "1.2", "Enabled", "Disabled"},
		{"TLS 1.3", "1.3", "Enabled", "Disabled"},
		{"public Enabled", "1.2", "Enabled", "Disabled"},
		{"public Disabled", "1.2", "Disabled", "Disabled"},
		{"public SecuredByPerimeter", "1.2", "SecuredByPerimeter", "Disabled"},
		{"outbound Enabled", "1.2", "Enabled", "Enabled"},
		{"outbound Disabled", "1.2", "Enabled", "Disabled"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			cfg := validServerConfig("srv")
			cfg.MinimalTLSVersion = tt.tls
			cfg.PublicNetworkAccess = tt.public
			cfg.RestrictOutboundNetworkAccess = tt.outbound

			got, err := m.CreateCluster(context.Background(), cfg)
			requireNoError(t, err)

			assertEqual(t, tt.tls, got.MinimalTLSVersion)
			assertEqual(t, tt.public, got.PublicNetworkAccess)
			assertEqual(t, tt.outbound, got.RestrictOutboundNetworkAccess)
		})
	}
}

func TestCreateServerAllowsEntraOnlyWithoutSQLCredentials(t *testing.T) {
	m := newTestMock()
	cfg := rdsdriver.ClusterConfig{
		ID:                        "entra-only",
		Location:                  "eastus",
		AzureADOnlyAuthentication: true,
		AzureADAdministrator: &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "Group",
			Login:             "db-admins",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		},
	}

	got, err := m.CreateCluster(context.Background(), cfg)
	requireNoError(t, err)

	if !got.AzureADOnlyAuthentication {
		t.Fatal("AzureADOnlyAuthentication = false, want true")
	}
	if got.MasterUsername == "" {
		t.Fatal("MasterUsername is empty")
	}

	admin, err := m.GetAADAdmin(context.Background(), "entra-only", "ActiveDirectory")
	requireNoError(t, err)
	assertEqual(t, cfg.AzureADAdministrator.Login, admin.Login)
	assertEqual(t, cfg.AzureADAdministrator.SID, admin.SID)
	assertEqual(t, cfg.AzureADAdministrator.TenantID, admin.TenantID)

	login := got.MasterUsername
	other, err := newTestMock().CreateCluster(context.Background(), cfg)
	requireNoError(t, err)
	assertEqual(t, login, other.MasterUsername)

	got.AzureADAdministrator.Login = "mutated"

	reread, err := m.DescribeClusters(context.Background(), []string{"entra-only"})
	requireNoError(t, err)
	assertEqual(t, login, reread[0].MasterUsername)
	assertEqual(t, cfg.AzureADAdministrator.Login, reread[0].AzureADAdministrator.Login)
}

func TestCreateServerEntraOnlyRequiresExternalAdministrator(t *testing.T) {
	validAdmin := func() *rdsdriver.AzureADAdministrator {
		return &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "User",
			Login:             "admin@contoso.com",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		}
	}

	tests := []struct {
		name       string
		mutate     func(*rdsdriver.ClusterConfig)
		wantReason string
	}{
		{
			"missing administrators",
			func(cfg *rdsdriver.ClusterConfig) { cfg.AzureADAdministrator = nil },
			reasonMissingExternalAdministratorWithAzureADOnlyAuth,
		},
		{
			"missing login",
			func(cfg *rdsdriver.ClusterConfig) { cfg.AzureADAdministrator.Login = "" },
			reasonInvalidExternalAdministratorLogin,
		},
		{
			"missing sid",
			func(cfg *rdsdriver.ClusterConfig) { cfg.AzureADAdministrator.SID = "" },
			reasonInvalidExternalAdministratorSid,
		},
		{
			"invalid administrator type",
			func(cfg *rdsdriver.ClusterConfig) { cfg.AzureADAdministrator.AdministratorType = "Bogus" },
			reasonInvalidParameterValue,
		},
		{
			"invalid principal type",
			func(cfg *rdsdriver.ClusterConfig) { cfg.AzureADAdministrator.PrincipalType = "Bogus" },
			reasonExternalAdministratorPrincipalType,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			cfg := rdsdriver.ClusterConfig{
				ID:                        "entra-only",
				Location:                  "eastus",
				AzureADOnlyAuthentication: true,
				AzureADAdministrator:      validAdmin(),
			}
			tt.mutate(&cfg)

			if _, err := m.CreateCluster(context.Background(), cfg); err == nil {
				t.Fatal("CreateCluster: expected an error")
			} else {
				requireValidationError(t, err, tt.wantReason)
			}
		})
	}
}

func TestCreateServerAcceptsExternalAdministratorWithoutOptionalFields(t *testing.T) {
	tests := []struct {
		name string
		cfg  rdsdriver.ClusterConfig
	}{
		{
			"supplied administrator",
			rdsdriver.ClusterConfig{
				ID:                 "srv",
				Location:           "eastus",
				MasterUsername:     "admin",
				MasterUserPassword: "Sup3rs3cret!",
				AzureADAdministrator: &rdsdriver.AzureADAdministrator{
					AdministratorType: "ActiveDirectory",
					Login:             "admin@contoso.com",
					SID:               "00000000-0000-0000-0000-000000000001",
				},
			},
		},
		{
			"Entra-only administrator",
			rdsdriver.ClusterConfig{
				ID:                        "srv",
				Location:                  "eastus",
				AzureADOnlyAuthentication: true,
				AzureADAdministrator: &rdsdriver.AzureADAdministrator{
					AdministratorType: "ActiveDirectory",
					Login:             "admin@contoso.com",
					SID:               "00000000-0000-0000-0000-000000000001",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			got, err := m.CreateCluster(context.Background(), tt.cfg)
			requireNoError(t, err)

			if tt.cfg.AzureADOnlyAuthentication && got.MasterUsername == "" {
				t.Fatal("MasterUsername is empty")
			}
			if got.AzureADAdministrator == nil {
				t.Fatal("AzureADAdministrator = nil")
			}
			assertEqual(t, tt.cfg.AzureADAdministrator.Login, got.AzureADAdministrator.Login)
			assertEqual(t, tt.cfg.AzureADAdministrator.SID, got.AzureADAdministrator.SID)
		})
	}
}

func TestCreateServerValidatesSuppliedExternalAdministrator(t *testing.T) {
	validAdmin := func() *rdsdriver.AzureADAdministrator {
		return &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "User",
			Login:             "admin@contoso.com",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		}
	}

	tests := []struct {
		name       string
		mutate     func(*rdsdriver.AzureADAdministrator)
		wantReason string
	}{
		{
			"missing login",
			func(admin *rdsdriver.AzureADAdministrator) { admin.Login = "" },
			reasonInvalidExternalAdministratorLogin,
		},
		{
			"missing sid",
			func(admin *rdsdriver.AzureADAdministrator) { admin.SID = "" },
			reasonInvalidExternalAdministratorSid,
		},
		{
			"invalid principal type",
			func(admin *rdsdriver.AzureADAdministrator) { admin.PrincipalType = "Bogus" },
			reasonExternalAdministratorPrincipalType,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()
			cfg := validServerConfig("srv")
			cfg.AzureADAdministrator = validAdmin()
			tt.mutate(cfg.AzureADAdministrator)

			if _, err := m.CreateCluster(context.Background(), cfg); err == nil {
				t.Fatal("CreateCluster: expected an error")
			} else {
				requireValidationError(t, err, tt.wantReason)
			}

			servers, err := m.DescribeClusters(context.Background(), nil)
			requireNoError(t, err)
			assertEqual(t, 0, len(servers))
		})
	}
}

func TestCreateServerRejectsExternalAdministratorMatchingSQLAdmin(t *testing.T) {
	externalAdmin := func(login string) *rdsdriver.AzureADAdministrator {
		return &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "User",
			Login:             login,
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		}
	}

	tests := []struct {
		name string
		cfg  func() rdsdriver.ClusterConfig
	}{
		{
			"provided SQL administrator login",
			func() rdsdriver.ClusterConfig {
				cfg := validServerConfig("srv")
				cfg.MasterUsername = "sqladmin"
				cfg.AzureADAdministrator = externalAdmin("SQLADMIN")

				return cfg
			},
		},
		{
			"generated Entra-only administrator login",
			func() rdsdriver.ClusterConfig {
				cfg := rdsdriver.ClusterConfig{
					ID:                        "entra-only",
					Location:                  "eastus",
					AzureADOnlyAuthentication: true,
					AzureADAdministrator: externalAdmin(
						generatedAzureSQLLogin("", "", "entra-only"),
					),
				}

				return cfg
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMock()

			if _, err := m.CreateCluster(context.Background(), tt.cfg()); err == nil {
				t.Fatal("CreateCluster: expected an error")
			} else {
				requireValidationError(t, err, reasonExternalAdministratorLoginSameAsSQLAdmin)
			}
		})
	}
}

func TestSetAADAdminUpdatesCachedPrincipalType(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cfg := validServerConfig("srv")
	cfg.AzureADAdministrator = &rdsdriver.AzureADAdministrator{
		AdministratorType: "ActiveDirectory",
		PrincipalType:     "Group",
		Login:             "old-group",
		SID:               "00000000-0000-0000-0000-000000000001",
		TenantID:          "00000000-0000-0000-0000-0000000000ff",
	}
	_, err := m.CreateCluster(ctx, cfg)
	requireNoError(t, err)

	_, err = m.SetAADAdmin(ctx, rdsdriver.AADAdminConfig{
		Server:   "srv",
		Login:    cfg.AzureADAdministrator.Login,
		SID:      cfg.AzureADAdministrator.SID,
		TenantID: cfg.AzureADAdministrator.TenantID,
	})
	requireNoError(t, err)

	servers, err := m.DescribeClusters(ctx, []string{"srv"})
	requireNoError(t, err)
	assertEqual(t, "Group", servers[0].AzureADAdministrator.PrincipalType)

	_, err = m.SetAADAdmin(ctx, rdsdriver.AADAdminConfig{
		Server:   "srv",
		Login:    "new-admin",
		SID:      "00000000-0000-0000-0000-000000000002",
		TenantID: cfg.AzureADAdministrator.TenantID,
	})
	requireNoError(t, err)

	servers, err = m.DescribeClusters(ctx, []string{"srv"})
	requireNoError(t, err)
	assertEqual(t, "new-admin", servers[0].AzureADAdministrator.Login)
	assertEqual(t, "", servers[0].AzureADAdministrator.PrincipalType)
}

func TestDeleteAADAdminRejectsEntraOnlyServerWithoutMutation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cfg := rdsdriver.ClusterConfig{
		ID:                        "entra-only",
		Location:                  "eastus",
		AzureADOnlyAuthentication: true,
		AzureADAdministrator: &rdsdriver.AzureADAdministrator{
			AdministratorType: "ActiveDirectory",
			PrincipalType:     "Group",
			Login:             "db-admins",
			SID:               "00000000-0000-0000-0000-000000000001",
			TenantID:          "00000000-0000-0000-0000-0000000000ff",
		},
	}
	_, err := m.CreateCluster(ctx, cfg)
	requireNoError(t, err)

	err = m.DeleteAADAdmin(ctx, "entra-only", "")
	requireValidationError(t, err, reasonInvalidServerAzureADAdminDeleteOperation)

	admin, err := m.GetAADAdmin(ctx, "entra-only", "")
	requireNoError(t, err)
	assertEqual(t, "db-admins", admin.Login)

	servers, err := m.DescribeClusters(ctx, []string{"entra-only"})
	requireNoError(t, err)
	if servers[0].AzureADAdministrator == nil {
		t.Fatal("AzureADAdministrator = nil after rejected delete")
	}
	assertEqual(t, "db-admins", servers[0].AzureADAdministrator.Login)
}

func TestCreateServerEntraOnlyStillRequiresLocation(t *testing.T) {
	m := newTestMock()
	cfg := rdsdriver.ClusterConfig{
		ID:                        "entra-only",
		AzureADOnlyAuthentication: true,
		AzureADAdministrator: &rdsdriver.AzureADAdministrator{
			Login:    "admin@contoso.com",
			SID:      "00000000-0000-0000-0000-000000000001",
			TenantID: "00000000-0000-0000-0000-0000000000ff",
		},
	}

	if _, err := m.CreateCluster(context.Background(), cfg); err == nil {
		t.Fatal("CreateCluster: expected an error")
	} else {
		requireValidationError(t, err, reasonInvalidParameterValue)
	}
}

func TestModifyClusterRejectsInvalidEnumsWithoutMutation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	cfg := validServerConfig("srv")
	cfg.MinimalTLSVersion = "1.1"
	cfg.PublicNetworkAccess = "Disabled"
	cfg.RestrictOutboundNetworkAccess = "Enabled"
	_, err := m.CreateCluster(ctx, cfg)
	requireNoError(t, err)

	tests := []struct {
		name  string
		input rdsdriver.ModifyInstanceInput
	}{
		{"TLS", rdsdriver.ModifyInstanceInput{MinimalTLSVersion: "9"}},
		{"public network", rdsdriver.ModifyInstanceInput{PublicNetworkAccess: "zz"}},
		{"outbound network", rdsdriver.ModifyInstanceInput{RestrictOutboundNetworkAccess: "maybe"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := m.ModifyCluster(ctx, "srv", tt.input); err == nil {
				t.Fatal("ModifyCluster: expected an error")
			} else {
				requireValidationError(t, err, reasonInvalidParameterValue)
			}

			got, err := m.DescribeClusters(ctx, []string{"srv"})
			requireNoError(t, err)
			assertEqual(t, "1.1", got[0].MinimalTLSVersion)
			assertEqual(t, "Disabled", got[0].PublicNetworkAccess)
			assertEqual(t, "Enabled", got[0].RestrictOutboundNetworkAccess)
		})
	}

	// Updates do not have to repeat the fields Azure requires only on create.
	updated, err := m.ModifyCluster(ctx, "srv", rdsdriver.ModifyInstanceInput{EngineVersion: "12.1"})
	requireNoError(t, err)
	assertEqual(t, "12.1", updated.EngineVersion)
}

func TestServerValidatesPrimaryIdentity(t *testing.T) {
	const (
		uaiOne = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/uai1"
		uaiTwo = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/uai2"
	)

	ctx := context.Background()

	t.Run("explicit primary without identity", func(t *testing.T) {
		m := newTestMock()
		cfg := validServerConfig("srv")
		cfg.PrimaryUserAssignedIdentityID = uaiOne

		if _, err := m.CreateCluster(ctx, cfg); err == nil {
			t.Fatal("CreateCluster: expected an error")
		} else {
			requireValidationError(t, err, reasonInvalidPrimaryIdentity)
		}

		servers, err := m.DescribeClusters(ctx, nil)
		requireNoError(t, err)
		assertEqual(t, 0, len(servers))
	})

	t.Run("replaced identity list leaves stale primary", func(t *testing.T) {
		m := newTestMock()
		cfg := validServerConfig("srv")
		cfg.Identity = &azureidentity.Identity{
			Type:         "UserAssigned",
			UserAssigned: map[string]*azureidentity.UserAssigned{uaiOne: {}},
		}
		cfg.PrimaryUserAssignedIdentityID = uaiOne
		_, err := m.CreateCluster(ctx, cfg)
		requireNoError(t, err)

		_, err = m.ModifyCluster(ctx, "srv", rdsdriver.ModifyInstanceInput{
			Identity: &azureidentity.Identity{
				Type:         "UserAssigned",
				UserAssigned: map[string]*azureidentity.UserAssigned{uaiTwo: {}},
			},
		})
		requireValidationError(t, err, reasonInvalidPrimaryIdentity)

		clusters, err := m.DescribeClusters(ctx, []string{"srv"})
		requireNoError(t, err)
		assertEqual(t, uaiOne, clusters[0].PrimaryUserAssignedIdentityID)
		assertEqual(t, 1, len(clusters[0].Identity.UserAssigned))
		if clusters[0].Identity.UserAssigned[uaiOne] == nil {
			t.Fatal("failed update removed the stored user-assigned identity")
		}
	})

	t.Run("unattached primary on update", func(t *testing.T) {
		m := newTestMock()
		cfg := validServerConfig("srv")
		cfg.Identity = &azureidentity.Identity{
			Type:         "UserAssigned",
			UserAssigned: map[string]*azureidentity.UserAssigned{uaiOne: {}},
		}
		_, err := m.CreateCluster(ctx, cfg)
		requireNoError(t, err)

		_, err = m.ModifyCluster(ctx, "srv", rdsdriver.ModifyInstanceInput{
			PrimaryUserAssignedIdentityID: uaiTwo,
		})
		requireValidationError(t, err, reasonInvalidPrimaryIdentity)

		clusters, err := m.DescribeClusters(ctx, []string{"srv"})
		requireNoError(t, err)
		assertEqual(t, "", clusters[0].PrimaryUserAssignedIdentityID)
	})

	t.Run("primary identity id matches without case", func(t *testing.T) {
		m := newTestMock()
		cfg := validServerConfig("srv")
		cfg.Identity = &azureidentity.Identity{
			Type:         "UserAssigned",
			UserAssigned: map[string]*azureidentity.UserAssigned{strings.ToUpper(uaiOne): {}},
		}
		cfg.PrimaryUserAssignedIdentityID = strings.ToLower(uaiOne)

		got, err := m.CreateCluster(ctx, cfg)
		requireNoError(t, err)
		assertEqual(t, cfg.PrimaryUserAssignedIdentityID, got.PrimaryUserAssignedIdentityID)
	})
}

func TestCreateDatabaseRejectsInvalidConfig(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	tests := []struct {
		slug       string
		cfg        rdsdriver.DatabaseConfig
		wantReason string
	}{
		{"bogus-sku", rdsdriver.DatabaseConfig{SKUName: "Bogus_9"}, reasonInvalidSKUName},
		{"standard-too-high", rdsdriver.DatabaseConfig{SKUName: "S13"}, reasonInvalidSKUName},
		{"premium-too-high", rdsdriver.DatabaseConfig{SKUName: "P16"}, reasonInvalidSKUName},
		{"standard-gap-after-S4", rdsdriver.DatabaseConfig{SKUName: "S5"}, reasonInvalidSKUName},
		{"standard-gap-after-S7", rdsdriver.DatabaseConfig{SKUName: "S8"}, reasonInvalidSKUName},
		{"premium-gap-after-P2", rdsdriver.DatabaseConfig{SKUName: "P3"}, reasonInvalidSKUName},
		{"premium-gap-after-P4", rdsdriver.DatabaseConfig{SKUName: "P5"}, reasonInvalidSKUName},
		{"leading-zero-capacity", rdsdriver.DatabaseConfig{SKUName: "S00"}, reasonInvalidSKUName},
		{"vcore-zero-capacity", rdsdriver.DatabaseConfig{SKUName: "GP_Gen5_0"}, reasonInvalidSKUName},
		{"vcore-without-capacity", rdsdriver.DatabaseConfig{SKUName: "GP_Gen5"}, reasonInvalidSKUName},
		{"vcore-invalid-family-split", rdsdriver.DatabaseConfig{SKUName: "GP_Bogus", SKUCapacity: 2}, reasonInvalidSKUName},
		{"vcore-invalid-family-embedded", rdsdriver.DatabaseConfig{SKUName: "GP_Bogus_2"}, reasonInvalidSKUName},
		{"vcore-extra-segment", rdsdriver.DatabaseConfig{SKUName: "GP_Gen5_Bogus_2"}, reasonInvalidSKUName},
		{"vcore-serverless-business-critical", rdsdriver.DatabaseConfig{SKUName: "BC_S_Gen5_2"}, reasonInvalidSKUName},
		{"vcore-serverless-fsv2", rdsdriver.DatabaseConfig{SKUName: "GP_S_Fsv2_2"}, reasonInvalidSKUName},
		{"tier-only-vcore-missing-family", rdsdriver.DatabaseConfig{SKUName: "GP", SKUCapacity: 2}, reasonInvalidSKUName},
		{"tier-only-vcore-missing-capacity", rdsdriver.DatabaseConfig{SKUName: "GP", SKUFamily: "Gen5"}, reasonInvalidSKUName},
		{"tier-only-vcore-invalid-family", rdsdriver.DatabaseConfig{SKUName: "BC", SKUFamily: "Bogus", SKUCapacity: 2}, reasonInvalidSKUName},
		{"gp-m-family", rdsdriver.DatabaseConfig{SKUName: "GP_M_8"}, reasonInvalidSKUName},
		{"business-critical-serverless-m", rdsdriver.DatabaseConfig{SKUName: "BC_S_M_8"}, reasonInvalidSKUName},
		{"lowercase-standard-gap", rdsdriver.DatabaseConfig{SKUName: "s5"}, reasonInvalidSKUName},
		{"data-warehouse-arbitrary-capacity", rdsdriver.DatabaseConfig{SKUName: "DW1c"}, reasonInvalidSKUName},
		{"data-warehouse-unsupported-capacity", rdsdriver.DatabaseConfig{SKUName: "DW101c"}, reasonInvalidSKUName},
		{"data-warehouse-without-suffix", rdsdriver.DatabaseConfig{SKUName: "DW100"}, reasonInvalidSKUName},
		{"invalid create mode", rdsdriver.DatabaseConfig{CreateMode: "Bogus"}, reasonInvalidParameterValue},
		{"invalid read scale", rdsdriver.DatabaseConfig{ReadScale: "maybe"}, reasonInvalidParameterValue},
		{
			"system assigned identity",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned"}},
			reasonInvalidParameterValue,
		},
		{
			"combined identity without space",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned,UserAssigned"}},
			reasonInvalidParameterValue,
		},
		{
			"combined identity with space",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned, UserAssigned"}},
			reasonInvalidParameterValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.slug, func(t *testing.T) {
			cfg := tt.cfg
			cfg.Server = "srv"
			cfg.Name = "db-" + tt.slug

			if _, err := m.CreateDatabase(ctx, cfg); err == nil {
				t.Fatal("CreateDatabase: expected an error")
			} else {
				requireValidationError(t, err, tt.wantReason)
			}

			if _, err := m.GetDatabase(ctx, cfg.Server, cfg.Name); cerrors.GetCode(err) != cerrors.NotFound {
				t.Fatalf("failed create stored a database: %v", err)
			}
		})
	}
}

func TestDatabaseAcceptsDocumentedDTUSKUs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	for _, sku := range []string{
		"S0", "S1", "S2", "S3", "S4", "S6", "S7", "S9", "S12",
		"P1", "P2", "P4", "P6", "P11", "P15",
	} {
		t.Run(sku, func(t *testing.T) {
			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:  "srv",
				Name:    "db-" + sku,
				SKUName: sku,
			})
			requireNoError(t, err)
			assertEqual(t, sku, db.SKUName)
		})
	}
}

func TestDatabaseAcceptsValidSKUsReadScalesAndIdentities(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	const uai = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/uai1"

	tests := []struct {
		name         string
		sku          string
		capacity     int
		wantSKU      string
		wantTier     string
		wantCapacity int
		read         string
		wantRead     string
		identity     *azureidentity.Identity
	}{
		{"default", "", 0, "GP_Gen5_2", "GeneralPurpose", 2, "", "Disabled", nil},
		{"basic", "Basic", 0, "Basic", "Basic", 0, "Disabled", "Disabled", nil},
		{"standard exact", "Standard", 0, "Standard", "Standard", 0, "Disabled", "Disabled", nil},
		{"standard minimum", "S0", 0, "S0", "Standard", 0, "Enabled", "Enabled", nil},
		{"standard maximum", "S12", 0, "S12", "Standard", 0, "Disabled", "Disabled", nil},
		{"premium exact", "Premium", 0, "Premium", "Premium", 0, "Disabled", "Disabled", nil},
		{"premium minimum", "P1", 0, "P1", "Premium", 0, "Enabled", "Enabled", nil},
		{"premium maximum", "P15", 0, "P15", "Premium", 0, "Disabled", "Disabled", nil},
		{"general purpose", "GP_Gen5_2", 0, "GP_Gen5_2", "GeneralPurpose", 2, "Enabled", "Enabled", nil},
		{"general purpose split capacity", "GP_Gen5", 2, "GP_Gen5", "GeneralPurpose", 2, "Enabled", "Enabled", nil},
		{"serverless split capacity", "GP_S_Gen5", 4, "GP_S_Gen5", "GeneralPurpose", 4, "Disabled", "Disabled", nil},
		{"serverless embedded capacity", "GP_S_Gen5_2", 0, "GP_S_Gen5_2", "GeneralPurpose", 2, "Disabled", "Disabled", nil},
		{"elastic pool objective", "ElasticPool", 0, "ElasticPool", "", 0, "Disabled", "Disabled", nil},
		{"free offer", "Free", 0, "Free", "", 0, "Disabled", "Disabled", nil},
		{"data warehouse", "DW100c", 0, "DW100c", "", 0, "Disabled", "Disabled", nil},
		{"business critical split capacity", "BC_Gen5", 4, "BC_Gen5", "BusinessCritical", 4, "Disabled", "Disabled", nil},
		{"business critical", "BC_Gen5_4", 0, "BC_Gen5_4", "BusinessCritical", 4, "Disabled", "Disabled", nil},
		{"hyperscale", "HS_Gen5_2", 0, "HS_Gen5_2", "Hyperscale", 2, "Enabled", "Enabled", nil},
		{"hyperscale PRMS", "HS_PRMS_2", 0, "HS_PRMS_2", "Hyperscale", 2, "Disabled", "Disabled", nil},
		{"hyperscale PRMS split capacity", "HS_PRMS", 2, "HS_PRMS", "Hyperscale", 2, "Disabled", "Disabled", nil},
		{"hyperscale MOPRMS", "HS_MOPRMS_2", 0, "HS_MOPRMS_2", "Hyperscale", 2, "Disabled", "Disabled", nil},
		{"hyperscale MOPRMS split capacity", "HS_MOPRMS", 2, "HS_MOPRMS", "Hyperscale", 2, "Disabled", "Disabled", nil},
		{"serverless hyperscale", "HS_S_Gen5_2", 0, "HS_S_Gen5_2", "Hyperscale", 2, "Enabled", "Enabled", nil},
		{"fsv2 family", "GP_Fsv2_8", 0, "GP_Fsv2_8", "GeneralPurpose", 8, "Disabled", "Disabled", nil},
		{"business critical fsv2 family", "BC_Fsv2_8", 0, "BC_Fsv2_8", "BusinessCritical", 8, "Disabled", "Disabled", nil},
		{"dc family", "GP_DC_2", 0, "GP_DC_2", "GeneralPurpose", 2, "Disabled", "Disabled", nil},
		{"identity None", "S0", 0, "S0", "Standard", 0, "Disabled", "Disabled", &azureidentity.Identity{Type: "None"}},
		{
			"identity UserAssigned",
			"S0",
			0,
			"S0",
			"Standard",
			0,
			"Disabled",
			"Disabled",
			&azureidentity.Identity{Type: "UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:      "srv",
				Name:        "db-" + tt.name,
				SKUName:     tt.sku,
				SKUCapacity: tt.capacity,
				ReadScale:   tt.read,
				Identity:    tt.identity,
			})
			requireNoError(t, err)

			assertEqual(t, tt.wantSKU, db.SKUName)
			assertEqual(t, tt.wantTier, db.SKUTier)
			assertEqual(t, tt.wantCapacity, db.SKUCapacity)
			assertEqual(t, tt.wantRead, db.ReadScale)
		})
	}
}

func TestDatabaseAcceptsExpandedSKUForms(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	tests := []struct {
		name         string
		sku          string
		family       string
		capacity     int
		wantSKU      string
		wantTier     string
		wantFamily   string
		wantCapacity int
	}{
		{"business critical M series", "BC_M_8", "", 0, "BC_M_8", "BusinessCritical", "M", 8},
		{"hyperscale 8IM", "HS_8IM_24", "", 0, "HS_8IM_24", "Hyperscale", "8IM", 24},
		{"tier-only general purpose", "GP", "Gen5", 2, "GP", "GeneralPurpose", "Gen5", 2},
		{"tier-only business critical", "BC", "Gen5", 2, "BC", "BusinessCritical", "Gen5", 2},
		{"tier-only lowercase family", "BC", "gen5", 2, "BC", "BusinessCritical", "Gen5", 2},
		{"tier-only Gen4 sample", "BC", "Gen4", 2, "BC", "BusinessCritical", "Gen4", 2},
		{"lowercase embedded vcore", "gp_gen5_2", "", 0, "gp_gen5_2", "GeneralPurpose", "Gen5", 2},
		{"lowercase DTU", "s0", "", 0, "s0", "Standard", "", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:      "srv",
				Name:        "db-" + tt.name,
				SKUName:     tt.sku,
				SKUFamily:   tt.family,
				SKUCapacity: tt.capacity,
			})
			requireNoError(t, err)

			assertEqual(t, tt.wantSKU, db.SKUName)
			assertEqual(t, tt.wantTier, db.SKUTier)
			assertEqual(t, tt.wantFamily, db.SKUFamily)
			assertEqual(t, tt.wantCapacity, db.SKUCapacity)

			got, err := m.GetDatabase(ctx, "srv", db.Name)
			requireNoError(t, err)
			assertEqual(t, tt.wantFamily, got.SKUFamily)
		})
	}
}

func TestUpdateDatabaseAcceptsTierOnlyVCoreSKU(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	if _, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:  "srv",
		Name:    "db1",
		SKUName: "GP_Gen5_2",
	}); err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	updated, err := m.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{
		Server:      "srv",
		Name:        "db1",
		SKUName:     "BC",
		SKUFamily:   "Gen5",
		SKUCapacity: 4,
	})
	requireNoError(t, err)

	assertEqual(t, "BC", updated.SKUName)
	assertEqual(t, "BusinessCritical", updated.SKUTier)
	assertEqual(t, "Gen5", updated.SKUFamily)
	assertEqual(t, 4, updated.SKUCapacity)
}

func TestDatabaseAcceptsDocumentedDataWarehouseSKUs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	for _, sku := range []string{
		"DW100c", "DW200c", "DW300c", "DW400c", "DW500c",
		"DW1000c", "DW1500c", "DW2000c", "DW2500c", "DW3000c",
		"DW5000c", "DW6000c", "DW7500c", "DW10000c", "DW15000c", "DW30000c",
	} {
		t.Run(sku, func(t *testing.T) {
			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:  "srv",
				Name:    "db-" + sku,
				SKUName: sku,
			})
			requireNoError(t, err)
			assertEqual(t, sku, db.SKUName)
		})
	}
}

func TestUpdateDatabaseAcceptsValidSKUForms(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	tests := []struct {
		name         string
		sku          string
		capacity     int
		wantCapacity int
	}{
		{"elastic pool objective", "ElasticPool", 0, 0},
		{"free offer", "Free", 0, 0},
		{"data warehouse", "DW100c", 0, 0},
		{"general purpose split capacity", "GP_Gen5", 2, 2},
		{"serverless split capacity", "GP_S_Gen5", 4, 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name := "db-" + tt.name
			_, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:  "srv",
				Name:    name,
				SKUName: "GP_Gen5_4",
			})
			requireNoError(t, err)

			updated, err := m.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:      "srv",
				Name:        name,
				SKUName:     tt.sku,
				SKUCapacity: tt.capacity,
			})
			requireNoError(t, err)
			assertEqual(t, tt.sku, updated.SKUName)
			assertEqual(t, tt.wantCapacity, updated.SKUCapacity)

			got, err := m.GetDatabase(ctx, "srv", name)
			requireNoError(t, err)
			assertEqual(t, tt.sku, got.SKUName)
			assertEqual(t, tt.wantCapacity, got.SKUCapacity)
		})
	}
}

func TestDatabaseAcceptsSupportedCreateModes(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)
	_, err = m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "source"})
	requireNoError(t, err)

	modes := []string{
		"",
		"Copy",
		"Default",
		"OnlineSecondary",
		"PointInTimeRestore",
		"Recovery",
		"Restore",
		"RestoreExternalBackup",
		"RestoreExternalBackupSecondary",
		"RestoreLongTermRetentionBackup",
		"Secondary",
	}

	for i, mode := range modes {
		cfg := rdsdriver.DatabaseConfig{
			Server:     "srv",
			Name:       "db-" + mode,
			CreateMode: mode,
		}
		if mode == "" {
			cfg.Name = "db-empty"
		}
		if mode == "Copy" || mode == "PointInTimeRestore" {
			cfg.SourceDatabaseID = "source"
		}

		if _, err := m.CreateDatabase(ctx, cfg); err != nil {
			t.Errorf("create mode #%d %q: %v", i, mode, err)
		}
	}
}

func TestUpdateDatabaseRejectsInvalidConfigWithoutMutation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)

	const uai = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/uai1"
	original := rdsdriver.DatabaseConfig{
		Server:    "srv",
		Name:      "appdb",
		SKUName:   "S0",
		ReadScale: "Enabled",
		Identity: &azureidentity.Identity{
			Type:         "UserAssigned",
			UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}},
		},
	}
	_, err = m.CreateDatabase(ctx, original)
	requireNoError(t, err)

	tests := []struct {
		name       string
		input      rdsdriver.DatabaseConfig
		wantReason string
	}{
		{"invalid SKU", rdsdriver.DatabaseConfig{SKUName: "Bogus_9"}, reasonInvalidSKUName},
		{"DTU gap S5", rdsdriver.DatabaseConfig{SKUName: "S5"}, reasonInvalidSKUName},
		{"DTU gap P3", rdsdriver.DatabaseConfig{SKUName: "P3"}, reasonInvalidSKUName},
		{"vcore without capacity", rdsdriver.DatabaseConfig{SKUName: "GP_Gen5"}, reasonInvalidSKUName},
		{"vcore invalid family with capacity", rdsdriver.DatabaseConfig{SKUName: "GP_Bogus", SKUCapacity: 2}, reasonInvalidSKUName},
		{"vcore invalid embedded family", rdsdriver.DatabaseConfig{SKUName: "GP_Bogus_2"}, reasonInvalidSKUName},
		{"data warehouse arbitrary capacity", rdsdriver.DatabaseConfig{SKUName: "DW1c"}, reasonInvalidSKUName},
		{"data warehouse unsupported capacity", rdsdriver.DatabaseConfig{SKUName: "DW101c"}, reasonInvalidSKUName},
		{"invalid create mode", rdsdriver.DatabaseConfig{CreateMode: "Bogus"}, reasonInvalidParameterValue},
		{"invalid read scale", rdsdriver.DatabaseConfig{ReadScale: "maybe"}, reasonInvalidParameterValue},
		{
			"invalid identity",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned"}},
			reasonInvalidParameterValue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.input
			cfg.Server = "srv"
			cfg.Name = "appdb"

			if _, err := m.UpdateDatabase(ctx, cfg); err == nil {
				t.Fatal("UpdateDatabase: expected an error")
			} else {
				requireValidationError(t, err, tt.wantReason)
			}

			got, err := m.GetDatabase(ctx, "srv", "appdb")
			requireNoError(t, err)
			assertEqual(t, "S0", got.SKUName)
			assertEqual(t, "Enabled", got.ReadScale)
			assertEqual(t, "UserAssigned", got.Identity.Type)
			assertEqual(t, 1, len(got.Identity.UserAssigned))
		})
	}
}

func TestTransparentDataEncryptionValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	_, err := m.CreateCluster(ctx, validServerConfig("srv"))
	requireNoError(t, err)
	_, err = m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "appdb"})
	requireNoError(t, err)

	tests := []struct {
		name  string
		state string
		want  string
	}{
		{"empty defaults to Enabled", "", rdsdriver.TDEStateEnabled},
		{"Enabled", rdsdriver.TDEStateEnabled, rdsdriver.TDEStateEnabled},
		{"Disabled", rdsdriver.TDEStateDisabled, rdsdriver.TDEStateDisabled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.SetTransparentDataEncryption(ctx, rdsdriver.TransparentDataEncryptionConfig{
				Server:   "srv",
				Database: "appdb",
				State:    tt.state,
			})
			requireNoError(t, err)
			assertEqual(t, tt.want, got.State)
		})
	}

	_, err = m.SetTransparentDataEncryption(ctx, rdsdriver.TransparentDataEncryptionConfig{
		Server:   "srv",
		Database: "appdb",
		State:    "Banana",
	})
	requireValidationError(t, err, reasonInvalidTDEUpdate)

	got, err := m.GetTransparentDataEncryption(ctx, "srv", "appdb")
	requireNoError(t, err)
	assertEqual(t, rdsdriver.TDEStateDisabled, got.State)
}
