package postgresflex_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func requireInvalidParameterValue(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("expected an error, got nil")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("expected *azcore.ResponseError, got %T: %v", err, err)
	}

	if respErr.StatusCode != http.StatusBadRequest || respErr.ErrorCode != "InvalidParameterValue" {
		t.Fatalf("got %d %s, want 400 InvalidParameterValue", respErr.StatusCode, respErr.ErrorCode)
	}
}

// TestServerRefusesInvalidCreateAndUpdate follows the repro in issue #2779:
// invalid creates and updates that lower the version or shrink storage answer
// 400 InvalidParameterValue and leave no state behind.
func TestServerRefusesInvalidCreateAndUpdate(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	pg1 := armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"),
			Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
			Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
		},
	}

	poller, err := servers.BeginCreate(ctx, "rg-1", "pg1", pg1, nil)
	if err != nil {
		t.Fatalf("create pg1: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create pg1 PollUntilDone: %v", err)
	}

	invalid := []struct {
		name, server string
		body         armpostgresqlflexibleservers.Server
	}{
		{"unknown version tier storage and backup retention", "odd", armpostgresqlflexibleservers.Server{
			Location: to.Ptr("eastus"),
			SKU: &armpostgresqlflexibleservers.SKU{
				Name: to.Ptr("nope"),
				Tier: to.Ptr(armpostgresqlflexibleservers.SKUTier("Nope")),
			},
			Properties: &armpostgresqlflexibleservers.ServerProperties{
				Version: to.Ptr(armpostgresqlflexibleservers.ServerVersion("99")),
				Storage: &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(7))},
				Backup:  &armpostgresqlflexibleservers.Backup{BackupRetentionDays: to.Ptr(int32(500))},
			},
		}},
		{"zone redundant HA on Burstable", "burst", armpostgresqlflexibleservers.Server{
			Location: to.Ptr("eastus"),
			SKU: &armpostgresqlflexibleservers.SKU{
				Name: to.Ptr("Standard_B1ms"),
				Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierBurstable),
			},
			Properties: &armpostgresqlflexibleservers.ServerProperties{
				AdministratorLogin:         to.Ptr("a"),
				AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
				HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
					Mode: to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant),
				},
			},
		}},
		{"missing administrator", "nologin", armpostgresqlflexibleservers.Server{
			Location:   to.Ptr("eastus"),
			Properties: &armpostgresqlflexibleservers.ServerProperties{},
		}},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			poller, err := servers.BeginCreate(ctx, "rg-1", tc.server, tc.body, nil)
			if err == nil {
				_, err = poller.PollUntilDone(ctx, nil)
			}

			requireInvalidParameterValue(t, err)

			if _, err := servers.Get(ctx, "rg-1", tc.server, nil); err == nil {
				t.Fatalf("refused create left %s behind", tc.server)
			} else if statusOf(t, err) != http.StatusNotFound {
				t.Fatalf("GET refused create %s: %v, want 404", tc.server, err)
			}
		})
	}

	t.Run("shrinking storage", func(t *testing.T) {
		poller, err := servers.BeginUpdate(ctx, "rg-1", "pg1", armpostgresqlflexibleservers.ServerForUpdate{
			Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
				Storage: &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(1))},
			},
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		requireInvalidParameterValue(t, err)
	})

	t.Run("lowering version", func(t *testing.T) {
		poller, err := servers.BeginCreate(ctx, "rg-1", "pg1", armpostgresqlflexibleservers.Server{
			Location: to.Ptr("eastus"),
			Properties: &armpostgresqlflexibleservers.ServerProperties{
				Version: to.Ptr(armpostgresqlflexibleservers.ServerVersionEleven),
			},
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}

		requireInvalidParameterValue(t, err)
	})

	got, err := servers.Get(ctx, "rg-1", "pg1", nil)
	if err != nil {
		t.Fatalf("get pg1: %v", err)
	}

	if got.Server.Properties == nil || got.Server.Properties.Version == nil ||
		*got.Server.Properties.Version != armpostgresqlflexibleservers.ServerVersion("16") {
		t.Fatalf("refused update changed pg1 version: %+v", got.Server.Properties)
	}

	if got.Server.Properties.Storage == nil || got.Server.Properties.Storage.StorageSizeGB == nil ||
		*got.Server.Properties.Storage.StorageSizeGB != 32 {
		t.Fatalf("refused update changed pg1 storage: %+v", got.Server.Properties)
	}

	if got.Server.SKU == nil || got.Server.SKU.Tier == nil ||
		*got.Server.SKU.Tier != armpostgresqlflexibleservers.SKUTierGeneralPurpose {
		t.Fatalf("refused update changed pg1 tier: %+v", got.Server.SKU)
	}
}

// TestServerRePutUsesUpdateValidation checks that a PUT against an existing
// server validates against its stored tier instead of create defaults.
func TestServerRePutUsesUpdateValidation(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	poller, err := servers.BeginCreate(ctx, "rg-1", "haupdate", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"),
			Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
			Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create haupdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create haupdate PollUntilDone: %v", err)
	}

	poller, err = servers.BeginCreate(ctx, "rg-1", "haupdate", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
				Mode: to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("re-PUT haupdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("re-PUT haupdate PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "haupdate", nil)
	if err != nil {
		t.Fatalf("get haupdate: %v", err)
	}

	if got.Server.Properties == nil || got.Server.Properties.HighAvailability == nil ||
		got.Server.Properties.HighAvailability.Mode == nil ||
		*got.Server.Properties.HighAvailability.Mode != armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant {
		t.Fatalf("re-PUT did not enable ZoneRedundant HA: %+v", got.Server.Properties)
	}

	if got.Server.SKU == nil || got.Server.SKU.Tier == nil ||
		*got.Server.SKU.Tier != armpostgresqlflexibleservers.SKUTierGeneralPurpose {
		t.Fatalf("re-PUT changed stored tier: %+v", got.Server.SKU)
	}
}

// TestServerReplicaWithoutAdministrator checks that the HTTP create path maps
// Replica, GeoRestore and ReviveDropped server creates to the driver restore
// exemption so administratorLogin is not required.
func TestServerReplicaWithoutAdministrator(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	sourceID := "/subscriptions/" + subID +
		"/resourceGroups/rg-1/providers/Microsoft.DBforPostgreSQL/flexibleServers/primary"

	poller, err := servers.BeginCreate(ctx, "rg-1", "primary", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"),
			Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
			Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create primary: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create primary PollUntilDone: %v", err)
	}

	for _, mode := range []string{"Replica", "GeoRestore", "ReviveDropped"} {
		t.Run(mode, func(t *testing.T) {
			name := "source-" + strings.ToLower(mode)

			poller, err := servers.BeginCreate(ctx, "rg-1", name, armpostgresqlflexibleservers.Server{
				Location: to.Ptr("eastus"),
				SKU: &armpostgresqlflexibleservers.SKU{
					Name: to.Ptr("Standard_D2s_v3"),
					Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
				},
				Properties: &armpostgresqlflexibleservers.ServerProperties{
					CreateMode:             to.Ptr(armpostgresqlflexibleservers.CreateMode(mode)),
					SourceServerResourceID: to.Ptr(sourceID),
					Version:                to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
				},
			}, nil)
			if err != nil {
				t.Fatalf("create %s: %v", mode, err)
			}

			if _, err := poller.PollUntilDone(ctx, nil); err != nil {
				t.Fatalf("create %s PollUntilDone: %v", mode, err)
			}

			got, err := servers.Get(ctx, "rg-1", name, nil)
			if err != nil {
				t.Fatalf("get %s: %v", mode, err)
			}

			if got.Server.Properties == nil || got.Server.Properties.State == nil ||
				*got.Server.Properties.State != armpostgresqlflexibleservers.ServerStateReady {
				t.Fatalf("%s state = %+v, want Ready", mode, got.Server.Properties)
			}
		})
	}
}

// rawServerPut sends a server PUT through the ARM SDK's pipeline so a JSON
// field this SDK version does not model (authConfig) can still be exercised
// with the real client transport and credentials.
func rawServerPut(t *testing.T, opts *arm.ClientOptions, name, body string) error {
	t.Helper()

	client, err := arm.NewClient("armpostgresqlflexibleservers", "v1.1.0", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("arm.NewClient: %v", err)
	}

	url := client.Endpoint() + "/subscriptions/" + subID + "/resourceGroups/rg-1/providers/" +
		"Microsoft.DBforPostgreSQL/flexibleServers/" + name + "?api-version=2021-06-01"

	req, err := runtime.NewRequest(context.Background(), http.MethodPut, url)
	if err != nil {
		t.Fatalf("runtime.NewRequest: %v", err)
	}

	if err := req.SetBody(streaming.NopCloser(strings.NewReader(body)), "application/json"); err != nil {
		t.Fatalf("SetBody: %v", err)
	}

	resp, err := client.Pipeline().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return runtime.NewResponseError(resp)
	}

	return nil
}

// TestServerAuthConfig checks that an Entra-only server (passwordAuth
// Disabled) may omit administratorLogin, while enabling password auth without
// one is still refused.
func TestServerAuthConfig(t *testing.T) {
	opts := newClientOpts(t)
	ctx := context.Background()

	servers, err := armpostgresqlflexibleservers.NewServersClient(subID, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatalf("NewServersClient: %v", err)
	}

	t.Run("entra only create without administrator", func(t *testing.T) {
		body := `{"location":"eastus","properties":{` +
			`"authConfig":{"activeDirectoryAuth":"Enabled","passwordAuth":"Disabled"},"version":"16"}}`

		if err := rawServerPut(t, opts, "entra-only", body); err != nil {
			t.Fatalf("entra-only create: %v", err)
		}

		got, err := servers.Get(ctx, "rg-1", "entra-only", nil)
		if err != nil {
			t.Fatalf("get entra-only: %v", err)
		}

		if got.Server.Properties == nil || got.Server.Properties.State == nil ||
			*got.Server.Properties.State != armpostgresqlflexibleservers.ServerStateReady {
			t.Fatalf("entra-only state = %+v, want Ready", got.Server.Properties)
		}
	})

	t.Run("password auth enabled without administrator", func(t *testing.T) {
		body := `{"location":"eastus","properties":{` +
			`"authConfig":{"activeDirectoryAuth":"Disabled","passwordAuth":"Enabled"},"version":"16"}}`

		err := rawServerPut(t, opts, "password-only", body)
		requireInvalidParameterValue(t, err)

		if _, err := servers.Get(ctx, "rg-1", "password-only", nil); err == nil {
			t.Fatal("refused create left password-only behind")
		} else if statusOf(t, err) != http.StatusNotFound {
			t.Fatalf("GET refused create: %v, want 404", err)
		}
	})
}

// TestServerStorageLimit checks Premium SSD v2's 64 TiB ceiling from the SDK:
// 65536 GiB is accepted and 65537 GiB is refused.
func TestServerStorageLimit(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	server := func(storage int32) armpostgresqlflexibleservers.Server {
		return armpostgresqlflexibleservers.Server{
			Location: to.Ptr("eastus"),
			SKU: &armpostgresqlflexibleservers.SKU{
				Name: to.Ptr("Standard_D2s_v3"),
				Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
			},
			Properties: &armpostgresqlflexibleservers.ServerProperties{
				AdministratorLogin:         to.Ptr("pgadm"),
				AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
				Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
				Storage:                    &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(storage)},
			},
		}
	}

	poller, err := servers.BeginCreate(ctx, "rg-1", "storage-max", server(65536), nil)
	if err != nil {
		t.Fatalf("create storage-max: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create storage-max PollUntilDone: %v", err)
	}

	poller, err = servers.BeginCreate(ctx, "rg-1", "storage-too-big", server(65537), nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	requireInvalidParameterValue(t, err)
}

// TestServerRefusesNegativeStorageAndRetention checks that signed storage and
// backup retention values reach validation on create, re-PUT and PATCH instead
// of being treated as zero defaults.
func TestServerRefusesNegativeStorageAndRetention(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	baseServer := func() armpostgresqlflexibleservers.Server {
		return armpostgresqlflexibleservers.Server{
			Location: to.Ptr("eastus"),
			SKU: &armpostgresqlflexibleservers.SKU{
				Name: to.Ptr("Standard_D2s_v3"),
				Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
			},
			Properties: &armpostgresqlflexibleservers.ServerProperties{
				AdministratorLogin:         to.Ptr("pgadm"),
				AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
				Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersion("16")),
			},
		}
	}

	for _, tc := range []struct {
		name   string
		server armpostgresqlflexibleservers.Server
	}{
		{"negative storage", func() armpostgresqlflexibleservers.Server {
			server := baseServer()
			server.Properties.Storage = &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(-1))}
			return server
		}()},
		{"negative retention", func() armpostgresqlflexibleservers.Server {
			server := baseServer()
			server.Properties.Backup = &armpostgresqlflexibleservers.Backup{BackupRetentionDays: to.Ptr(int32(-1))}
			return server
		}()},
	} {
		t.Run("create "+tc.name, func(t *testing.T) {
			poller, err := servers.BeginCreate(ctx, "rg-1", "negative-create", tc.server, nil)
			if err == nil {
				_, err = poller.PollUntilDone(ctx, nil)
			}
			requireInvalidParameterValue(t, err)
			if _, err := servers.Get(ctx, "rg-1", "negative-create", nil); err == nil {
				t.Fatal("refused create left negative-create behind")
			} else if statusOf(t, err) != http.StatusNotFound {
				t.Fatalf("GET refused create: %v, want 404", err)
			}
		})
	}

	poller, err := servers.BeginCreate(ctx, "rg-1", "pgupdate", baseServer(), nil)
	if err != nil {
		t.Fatalf("create pgupdate: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create pgupdate PollUntilDone: %v", err)
	}

	t.Run("re-PUT negative storage", func(t *testing.T) {
		server := baseServer()
		server.Properties.Storage = &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(-1))}
		poller, err := servers.BeginCreate(ctx, "rg-1", "pgupdate", server, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}
		requireInvalidParameterValue(t, err)
	})

	t.Run("PATCH negative storage with changed tags", func(t *testing.T) {
		poller, err := servers.BeginUpdate(ctx, "rg-1", "pgupdate", armpostgresqlflexibleservers.ServerForUpdate{
			Tags: map[string]*string{"env": to.Ptr("prod")},
			Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
				Storage: &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(-1))},
			},
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}
		requireInvalidParameterValue(t, err)
	})

	t.Run("PATCH negative retention", func(t *testing.T) {
		poller, err := servers.BeginUpdate(ctx, "rg-1", "pgupdate", armpostgresqlflexibleservers.ServerForUpdate{
			Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
				Backup: &armpostgresqlflexibleservers.Backup{BackupRetentionDays: to.Ptr(int32(-1))},
			},
		}, nil)
		if err == nil {
			_, err = poller.PollUntilDone(ctx, nil)
		}
		requireInvalidParameterValue(t, err)
	})

	got, err := servers.Get(ctx, "rg-1", "pgupdate", nil)
	if err != nil {
		t.Fatalf("get pgupdate: %v", err)
	}
	if got.Server.Tags != nil {
		t.Fatalf("refused PATCH changed tags: %+v", got.Server.Tags)
	}
	if got.Server.Properties == nil || got.Server.Properties.Storage == nil ||
		got.Server.Properties.Storage.StorageSizeGB == nil ||
		*got.Server.Properties.Storage.StorageSizeGB != 32 {
		t.Fatalf("refused update changed pgupdate storage: %+v", got.Server.Properties)
	}
}
