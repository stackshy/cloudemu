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
		slug string
		cfg  rdsdriver.DatabaseConfig
	}{
		{"bogus-sku", rdsdriver.DatabaseConfig{SKUName: "Bogus_9"}},
		{"standard-too-high", rdsdriver.DatabaseConfig{SKUName: "S13"}},
		{"premium-too-high", rdsdriver.DatabaseConfig{SKUName: "P16"}},
		{"leading-zero-capacity", rdsdriver.DatabaseConfig{SKUName: "S00"}},
		{"vcore-zero-capacity", rdsdriver.DatabaseConfig{SKUName: "GP_Gen5_0"}},
		{"invalid create mode", rdsdriver.DatabaseConfig{CreateMode: "Bogus"}},
		{"invalid read scale", rdsdriver.DatabaseConfig{ReadScale: "maybe"}},
		{
			"system assigned identity",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned"}},
		},
		{
			"combined identity without space",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned,UserAssigned"}},
		},
		{
			"combined identity with space",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned, UserAssigned"}},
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
				requireValidationError(t, err, reasonInvalidParameterValue)
			}

			if _, err := m.GetDatabase(ctx, cfg.Server, cfg.Name); cerrors.GetCode(err) != cerrors.NotFound {
				t.Fatalf("failed create stored a database: %v", err)
			}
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
		name     string
		sku      string
		wantSKU  string
		read     string
		wantRead string
		identity *azureidentity.Identity
	}{
		{"default", "", "GP_Gen5_2", "", "Disabled", nil},
		{"basic", "Basic", "Basic", "Disabled", "Disabled", nil},
		{"standard minimum", "S0", "S0", "Enabled", "Enabled", nil},
		{"standard maximum", "S12", "S12", "Disabled", "Disabled", nil},
		{"premium minimum", "P1", "P1", "Enabled", "Enabled", nil},
		{"premium maximum", "P15", "P15", "Disabled", "Disabled", nil},
		{"general purpose", "GP_Gen5_2", "GP_Gen5_2", "Enabled", "Enabled", nil},
		{"business critical", "BC_Gen5_4", "BC_Gen5_4", "Disabled", "Disabled", nil},
		{"serverless hyperscale", "HS_S_Gen5_2", "HS_S_Gen5_2", "Enabled", "Enabled", nil},
		{"fsv2 family", "GP_Fsv2_8", "GP_Fsv2_8", "Disabled", "Disabled", nil},
		{"identity None", "S0", "S0", "Disabled", "Disabled", &azureidentity.Identity{Type: "None"}},
		{
			"identity UserAssigned",
			"S0",
			"S0",
			"Disabled",
			"Disabled",
			&azureidentity.Identity{Type: "UserAssigned", UserAssigned: map[string]*azureidentity.UserAssigned{uai: {}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{
				Server:    "srv",
				Name:      "db-" + tt.name,
				SKUName:   tt.sku,
				ReadScale: tt.read,
				Identity:  tt.identity,
			})
			requireNoError(t, err)

			assertEqual(t, tt.wantSKU, db.SKUName)
			assertEqual(t, tt.wantRead, db.ReadScale)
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
		name  string
		input rdsdriver.DatabaseConfig
	}{
		{"invalid SKU", rdsdriver.DatabaseConfig{SKUName: "Bogus_9"}},
		{"invalid create mode", rdsdriver.DatabaseConfig{CreateMode: "Bogus"}},
		{"invalid read scale", rdsdriver.DatabaseConfig{ReadScale: "maybe"}},
		{
			"invalid identity",
			rdsdriver.DatabaseConfig{Identity: &azureidentity.Identity{Type: "SystemAssigned"}},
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
				requireValidationError(t, err, reasonInvalidParameterValue)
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
	requireValidationError(t, err, reasonInvalidParameterValue)

	got, err := m.GetTransparentDataEncryption(ctx, "srv", "appdb")
	requireNoError(t, err)
	assertEqual(t, rdsdriver.TDEStateDisabled, got.State)
}
