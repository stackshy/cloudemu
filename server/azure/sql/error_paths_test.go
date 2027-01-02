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
	}{
		{
			"invalid SKU",
			armsql.Database{Location: to.Ptr("eastus"), SKU: &armsql.SKU{Name: to.Ptr("Bogus_9")}},
		},
		{
			"invalid create mode",
			armsql.Database{
				Location:   to.Ptr("eastus"),
				Properties: &armsql.DatabaseProperties{CreateMode: to.Ptr(armsql.CreateMode("Bogus"))},
			},
		},
		{
			"invalid read scale",
			armsql.Database{
				Location:   to.Ptr("eastus"),
				Properties: &armsql.DatabaseProperties{ReadScale: to.Ptr(armsql.DatabaseReadScale("maybe"))},
			},
		},
		{
			"invalid identity type",
			armsql.Database{
				Location: to.Ptr("eastus"),
				Identity: &armsql.DatabaseIdentity{Type: to.Ptr(armsql.DatabaseIdentityType("SystemAssigned"))},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			poller, err := dbs.BeginCreateOrUpdate(ctx, "rg-1", "srv1", "bad-db", tt.database, nil)
			if err == nil {
				_, err = poller.PollUntilDone(ctx, nil)
			}

			requireSDKError(t, err, "InvalidParameterValue")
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

		requireSDKError(t, err, "InvalidParameterValue")
	})
}
