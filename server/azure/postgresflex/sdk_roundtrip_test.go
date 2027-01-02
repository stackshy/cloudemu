package postgresflex_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

// subID is the subscription the SDK clients are constructed against.
const subID = "sub-1"

// newClientOpts wires an in-memory Postgres Flex server and returns SDK client
// options pointed at it. Postgres Flex has no ClientFactory in this SDK version,
// so each test constructs the specific client it needs from these options.
func newClientOpts(t *testing.T) *arm.ClientOptions {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{PostgresFlex: cloudP.PostgresFlex})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	for _, rg := range []string{"rg-1", "rg-team-a", "rg-team-b"} {
		ensureRG(t, ts, subID, rg)
	}

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: ts.URL,
				Audience: "https://management.azure.com",
			},
		},
	}

	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

func newSDKClient(t *testing.T) *armpostgresqlflexibleservers.ServersClient {
	t.Helper()

	c, err := armpostgresqlflexibleservers.NewServersClient(subID, sdkconfig.AzureCredential(), newClientOpts(t))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestSDKPostgresFlexLocationCapabilities(t *testing.T) {
	ctx := context.Background()
	capabilities, err := armpostgresqlflexibleservers.NewLocationBasedCapabilitiesClient(
		subID, sdkconfig.AzureCredential(), newClientOpts(t))
	if err != nil {
		t.Fatalf("NewLocationBasedCapabilitiesClient: %v", err)
	}

	page, err := capabilities.NewExecutePager("eastus", nil).NextPage(ctx)
	if err != nil {
		t.Fatalf("NewExecutePager: %v", err)
	}
	if len(page.Value) != 1 {
		t.Fatalf("got %d location capabilities, want 1", len(page.Value))
	}

	location := page.Value[0]
	if location.GeoBackupSupported == nil || !*location.GeoBackupSupported ||
		location.ZoneRedundantHaSupported == nil || !*location.ZoneRedundantHaSupported ||
		location.ZoneRedundantHaAndGeoBackupSupported == nil ||
		!*location.ZoneRedundantHaAndGeoBackupSupported {
		t.Fatalf("location flags = %+v", location)
	}
	if len(location.SupportedHAMode) != 2 {
		t.Fatalf("supported HA modes = %v", location.SupportedHAMode)
	}
	if len(location.SupportedFlexibleServerEditions) != 3 {
		t.Fatalf("got %d editions, want 3",
			len(location.SupportedFlexibleServerEditions))
	}

	var burstable *armpostgresqlflexibleservers.FlexibleServerEditionCapability
	for _, edition := range location.SupportedFlexibleServerEditions {
		if edition.Name != nil && *edition.Name == "Burstable" {
			burstable = edition

			break
		}
	}
	if burstable == nil {
		t.Fatal("Burstable edition not found")
	}
	if burstable.Status == nil || *burstable.Status != "Available" {
		t.Fatalf("Burstable status = %v, want Available", burstable.Status)
	}
	if len(burstable.SupportedServerVersions) != 8 {
		t.Fatalf("got %d Burstable versions, want 8",
			len(burstable.SupportedServerVersions))
	}

	var defaultVersion *armpostgresqlflexibleservers.ServerVersionCapability
	for _, version := range burstable.SupportedServerVersions {
		if version.Name != nil && *version.Name == "16" {
			defaultVersion = version

			break
		}
	}
	if defaultVersion == nil {
		t.Fatal("PostgreSQL 16 version not found")
	}
	if defaultVersion.Status == nil || *defaultVersion.Status != "Default" {
		t.Fatalf("version 16 status = %v, want Default", defaultVersion.Status)
	}
	if len(defaultVersion.SupportedVcores) != 8 {
		t.Fatalf("got %d Burstable vCores, want 8",
			len(defaultVersion.SupportedVcores))
	}

	b1ms := defaultVersion.SupportedVcores[0]
	if b1ms.Name == nil || *b1ms.Name != "Standard_B1ms" ||
		b1ms.VCores == nil || *b1ms.VCores != 1 ||
		b1ms.SupportedMemoryPerVcoreMB == nil ||
		*b1ms.SupportedMemoryPerVcoreMB != 2048 ||
		b1ms.SupportedIops == nil || *b1ms.SupportedIops != 640 {
		t.Fatalf("Standard_B1ms vCore capability = %+v", b1ms)
	}

	var managedDisk *armpostgresqlflexibleservers.StorageEditionCapability
	for _, storageEdition := range burstable.SupportedStorageEditions {
		if storageEdition.Name != nil && *storageEdition.Name == "ManagedDisk" {
			managedDisk = storageEdition

			break
		}
	}
	if managedDisk == nil {
		t.Fatal("ManagedDisk storage edition not found")
	}
	if len(managedDisk.SupportedStorageMB) != 12 {
		t.Fatalf("got %d storage sizes, want 12",
			len(managedDisk.SupportedStorageMB))
	}

	storage := managedDisk.SupportedStorageMB[0]
	if storage.Name == nil || *storage.Name != "32768" ||
		storage.StorageSizeMB == nil || *storage.StorageSizeMB != 32768 ||
		storage.SupportedIops == nil || *storage.SupportedIops != 120 {
		t.Fatalf("32768 MB storage capability = %+v", storage)
	}

	largestStorage := managedDisk.SupportedStorageMB[len(managedDisk.SupportedStorageMB)-1]
	if largestStorage.Name == nil || *largestStorage.Name != "33553408" ||
		largestStorage.StorageSizeMB == nil || *largestStorage.StorageSizeMB != 33553408 ||
		largestStorage.SupportedIops == nil || *largestStorage.SupportedIops != 20000 {
		t.Fatalf("33553408 MB storage capability = %+v", largestStorage)
	}
}

func TestSDKPostgresFlexLocationCapabilitiesRejectInvalidLocation(t *testing.T) {
	ctx := context.Background()
	capabilities, err := armpostgresqlflexibleservers.NewLocationBasedCapabilitiesClient(
		subID, sdkconfig.AzureCredential(), newClientOpts(t))
	if err != nil {
		t.Fatalf("NewLocationBasedCapabilitiesClient: %v", err)
	}

	_, err = capabilities.NewExecutePager("marswest", nil).NextPage(ctx)

	var responseErr *azcore.ResponseError
	if !errors.As(err, &responseErr) {
		t.Fatalf("NewExecutePager: got %T %v, want *azcore.ResponseError", err, err)
	}
	if responseErr.StatusCode != http.StatusBadRequest ||
		responseErr.ErrorCode != "InvalidLocation" {
		t.Fatalf("NewExecutePager: got HTTP %d %q, want 400 InvalidLocation",
			responseErr.StatusCode, responseErr.ErrorCode)
	}
}

func TestSDKPostgresFlexServerLifecycle(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	poller, err := servers.BeginCreate(ctx, "rg-1", "srv1", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_B1ms"),
			Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierBurstable),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadmin"),
			AdministratorLoginPassword: to.Ptr("Sup3rs3cret!"),
			Version:                    to.Ptr(armpostgresqlflexibleservers.ServerVersionFourteen),
			Storage: &armpostgresqlflexibleservers.Storage{
				StorageSizeGB: to.Ptr(int32(64)),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	resp, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	if resp.Server.Name == nil || *resp.Server.Name != "srv1" {
		t.Fatalf("got name %v, want srv1", resp.Server.Name)
	}

	got, err := servers.Get(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Server.Properties == nil ||
		got.Server.Properties.FullyQualifiedDomainName == nil ||
		*got.Server.Properties.FullyQualifiedDomainName == "" {
		t.Fatal("expected FullyQualifiedDomainName set")
	}

	if got.Server.Properties.State == nil || *got.Server.Properties.State != armpostgresqlflexibleservers.ServerStateReady {
		t.Fatalf("expected state Ready, got %v", got.Server.Properties.State)
	}

	// The SKU tier must round-trip: terraform-provider-azurerm reconstructs
	// sku_name from name+tier and drops it entirely when tier is missing,
	// producing perpetual plan drift. Both halves must come back.
	if got.Server.SKU == nil || got.Server.SKU.Name == nil || *got.Server.SKU.Name != "Standard_B1ms" {
		t.Fatalf("expected sku name Standard_B1ms, got %+v", got.Server.SKU)
	}

	if got.Server.SKU.Tier == nil || *got.Server.SKU.Tier != armpostgresqlflexibleservers.SKUTierBurstable {
		t.Fatalf("expected sku tier Burstable, got %v", got.Server.SKU.Tier)
	}

	// Real Azure always returns properties.backup with a default retention of 7.
	if got.Server.Properties.Backup == nil || got.Server.Properties.Backup.BackupRetentionDays == nil ||
		*got.Server.Properties.Backup.BackupRetentionDays != 7 {
		t.Fatalf("expected default backupRetentionDays 7, got %+v", got.Server.Properties.Backup)
	}

	// List under the resource group.
	pager := servers.NewListByResourceGroupPager("rg-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d servers, want 1", len(page.Value))
	}

	delPoller, err := servers.BeginDelete(ctx, "rg-1", "srv1", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Delete PollUntilDone: %v", err)
	}

	if _, err := servers.Get(ctx, "rg-1", "srv1", nil); err == nil {
		t.Fatal("expected NotFound after Delete")
	}
}

func TestSDKPostgresFlexUpdateAndLifecycle(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	createPoller, err := servers.BeginCreate(ctx, "rg-1", "srv2", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU:      &armpostgresqlflexibleservers.SKU{Name: to.Ptr("Standard_B1ms")},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	// PATCH (resize storage + bump SKU).
	patchPoller, err := servers.BeginUpdate(ctx, "rg-1", "srv2", armpostgresqlflexibleservers.ServerForUpdate{
		SKU: &armpostgresqlflexibleservers.SKU{Name: to.Ptr("Standard_D2s_v3")},
		Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
			Storage: &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr(int32(256))},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	if _, err := patchPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Update PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if got.Server.SKU == nil || *got.Server.SKU.Name != "Standard_D2s_v3" {
		t.Fatalf("expected SKU Standard_D2s_v3 after patch, got %+v", got.Server.SKU)
	}

	if got.Server.Properties == nil ||
		got.Server.Properties.Storage == nil ||
		got.Server.Properties.Storage.StorageSizeGB == nil ||
		*got.Server.Properties.Storage.StorageSizeGB != 256 {
		t.Fatalf("expected storage 256 after patch")
	}

	// Stop.
	stopPoller, err := servers.BeginStop(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("BeginStop: %v", err)
	}

	if _, err := stopPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Stop PollUntilDone: %v", err)
	}

	got, err = servers.Get(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("Get after stop: %v", err)
	}

	if got.Server.Properties == nil || got.Server.Properties.State == nil ||
		*got.Server.Properties.State != armpostgresqlflexibleservers.ServerStateStopped {
		t.Fatalf("expected state Stopped, got %v", got.Server.Properties.State)
	}

	// Start.
	startPoller, err := servers.BeginStart(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("BeginStart: %v", err)
	}

	if _, err := startPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Start PollUntilDone: %v", err)
	}

	// Restart.
	restartPoller, err := servers.BeginRestart(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("BeginRestart: %v", err)
	}

	if _, err := restartPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Restart PollUntilDone: %v", err)
	}

	got, err = servers.Get(ctx, "rg-1", "srv2", nil)
	if err != nil {
		t.Fatalf("Get after restart: %v", err)
	}

	if got.Server.Properties == nil || got.Server.Properties.State == nil ||
		*got.Server.Properties.State != armpostgresqlflexibleservers.ServerStateReady {
		t.Fatalf("expected state Ready after restart, got %v", got.Server.Properties.State)
	}
}

// TestSDKPostgresFlexSkuAndBackupRoundTrip covers a GeneralPurpose SKU and a
// non-default backup retention: both must survive create->get unchanged so a
// terraform plan reports no drift on sku_name / backup_retention_days.
func TestSDKPostgresFlexSkuAndBackupRoundTrip(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	poller, err := servers.BeginCreate(ctx, "rg-1", "gp1", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"),
			Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
			Backup: &armpostgresqlflexibleservers.Backup{
				BackupRetentionDays: to.Ptr(int32(21)),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "gp1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Server.SKU == nil || got.Server.SKU.Tier == nil ||
		*got.Server.SKU.Tier != armpostgresqlflexibleservers.SKUTierGeneralPurpose {
		t.Fatalf("expected tier GeneralPurpose, got %+v", got.Server.SKU)
	}

	if got.Server.Properties.Backup == nil || got.Server.Properties.Backup.BackupRetentionDays == nil ||
		*got.Server.Properties.Backup.BackupRetentionDays != 21 {
		t.Fatalf("expected backupRetentionDays 21, got %+v", got.Server.Properties.Backup)
	}
}

func TestSDKPostgresFlexHighAvailability(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	createPoller, err := servers.BeginCreate(ctx, "rg-1", "ha1", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"), Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
			HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
				Mode:                    to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant),
				StandbyAvailabilityZone: to.Ptr("2"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Create PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "ha1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	ha := got.Server.Properties.HighAvailability
	if ha == nil || ha.Mode == nil {
		t.Fatal("expected highAvailability to round-trip, got nil")
	}

	if *ha.Mode != armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant {
		t.Fatalf("mode = %v, want ZoneRedundant", *ha.Mode)
	}

	if ha.StandbyAvailabilityZone == nil || *ha.StandbyAvailabilityZone != "2" {
		t.Fatalf("standbyAvailabilityZone = %v, want 2", ha.StandbyAvailabilityZone)
	}
}

// TestSDKPostgresFlexHighAvailabilityUpdate covers the PATCH path: the case
// that previously silently dropped highAvailability on PostgreSQL. A server
// created with HA disabled is switched to ZoneRedundant via BeginUpdate, then
// disabled again, clearing the standby zone.
func TestSDKPostgresFlexHighAvailabilityUpdate(t *testing.T) {
	servers := newSDKClient(t)
	ctx := context.Background()

	createPoller, err := servers.BeginCreate(ctx, "rg-1", "haupd", armpostgresqlflexibleservers.Server{
		Location: to.Ptr("eastus"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2s_v3"), Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin:         to.Ptr("pgadm"),
			AdministratorLoginPassword: to.Ptr("P@ssw0rd1234"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreate: %v", err)
	}

	if _, err := createPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Create PollUntilDone: %v", err)
	}

	patchPoller, err := servers.BeginUpdate(ctx, "rg-1", "haupd", armpostgresqlflexibleservers.ServerForUpdate{
		Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
			HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
				Mode:                    to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant),
				StandbyAvailabilityZone: to.Ptr("3"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate(enable): %v", err)
	}

	if _, err := patchPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Update(enable) PollUntilDone: %v", err)
	}

	got, err := servers.Get(ctx, "rg-1", "haupd", nil)
	if err != nil {
		t.Fatalf("Get after enable: %v", err)
	}

	haEnabled := got.Server.Properties.HighAvailability
	if haEnabled == nil || haEnabled.Mode == nil ||
		*haEnabled.Mode != armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant {
		t.Fatalf("after PATCH enable: mode = %v, want ZoneRedundant", got.Server.Properties.HighAvailability)
	}

	if haEnabled.StandbyAvailabilityZone == nil || *haEnabled.StandbyAvailabilityZone != "3" {
		t.Errorf("after PATCH enable: standbyAvailabilityZone = %v, want 3", haEnabled.StandbyAvailabilityZone)
	}

	disablePoller, err := servers.BeginUpdate(ctx, "rg-1", "haupd", armpostgresqlflexibleservers.ServerForUpdate{
		Properties: &armpostgresqlflexibleservers.ServerPropertiesForUpdate{
			HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
				Mode: to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeDisabled),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate(disable): %v", err)
	}

	if _, err := disablePoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Update(disable) PollUntilDone: %v", err)
	}

	got, err = servers.Get(ctx, "rg-1", "haupd", nil)
	if err != nil {
		t.Fatalf("Get after disable: %v", err)
	}

	ha := got.Server.Properties.HighAvailability
	if ha == nil || ha.Mode == nil || *ha.Mode != armpostgresqlflexibleservers.HighAvailabilityModeDisabled {
		t.Fatalf("after PATCH disable: mode = %v, want Disabled", ha)
	}

	if ha.StandbyAvailabilityZone != nil && *ha.StandbyAvailabilityZone != "" {
		t.Errorf("disabling HA left a stale standbyAvailabilityZone: %v", *ha.StandbyAvailabilityZone)
	}
}
