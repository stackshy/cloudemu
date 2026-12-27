package keyvault_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	delSub      = "00000000-0000-0000-0000-0000000000aa"
	delRG       = "rg-deleted-vaults"
	delLocation = "eastus"
	delTenant   = "11111111-1111-1111-1111-111111111111"
)

func delARMOptions(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}
}

func newDeletedVaultsClient(t *testing.T) *armkeyvault.VaultsClient {
	c, _ := newDeletedVaultsEnv(t)

	return c
}

func newDeletedVaultsEnv(t *testing.T) (*armkeyvault.VaultsClient, *httptest.Server) {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.New(azureserver.DriversFrom(cloudemu.NewAzure(config.WithAzureSubscriptions(delSub)))))
	t.Cleanup(ts.Close)

	rgs, err := armresources.NewResourceGroupsClient(delSub, sdkconfig.AzureCredential(), delARMOptions(ts))
	if err != nil {
		t.Fatalf("resource groups client: %v", err)
	}

	if _, err = rgs.CreateOrUpdate(context.Background(), delRG,
		armresources.ResourceGroup{Location: to.Ptr(delLocation)}, nil); err != nil {
		t.Fatalf("create resource group: %v", err)
	}

	c, err := armkeyvault.NewVaultsClient(delSub, sdkconfig.AzureCredential(), delARMOptions(ts))
	if err != nil {
		t.Fatalf("vaults client: %v", err)
	}

	return c, ts
}

func createVault(ctx context.Context, c *armkeyvault.VaultsClient, name string, mode *armkeyvault.CreateMode,
	purgeProtection *bool,
) error {
	poller, err := c.BeginCreateOrUpdate(ctx, delRG, name, armkeyvault.VaultCreateOrUpdateParameters{
		Location: to.Ptr(delLocation),
		Properties: &armkeyvault.VaultProperties{
			TenantID:                  to.Ptr(delTenant),
			SKU:                       &armkeyvault.SKU{Family: to.Ptr(armkeyvault.SKUFamilyA), Name: to.Ptr(armkeyvault.SKUNameStandard)},
			SoftDeleteRetentionInDays: to.Ptr(int32(7)),
			EnablePurgeProtection:     purgeProtection,
			CreateMode:                mode,
		},
	}, nil)
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}

func respStatus(t *testing.T, err error) (int, string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("want an *azcore.ResponseError, got %v", err)
	}

	return re.StatusCode, re.ErrorCode
}

func TestSDKDeleteSoftDeletesThenPurgeFreesName(t *testing.T) {
	c := newDeletedVaultsClient(t)
	ctx := context.Background()

	if err := createVault(ctx, c, "kv-del", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := c.Delete(ctx, delRG, "kv-del", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := c.Get(ctx, delRG, "kv-del", nil); err == nil {
		t.Fatal("a soft-deleted vault must not be gettable as a live vault")
	}

	got, err := c.GetDeleted(ctx, "kv-del", delLocation, nil)
	if err != nil {
		t.Fatalf("GetDeleted: %v", err)
	}

	p := got.Properties
	if p == nil || p.VaultID == nil || p.DeletionDate == nil || p.ScheduledPurgeDate == nil {
		t.Fatalf("deleted vault is missing properties: %+v", p)
	}

	if want := p.DeletionDate.AddDate(0, 0, 7); !p.ScheduledPurgeDate.Equal(want) {
		t.Errorf("scheduledPurgeDate = %v, want deletionDate + 7d = %v", p.ScheduledPurgeDate, want)
	}

	pager := c.NewListDeletedPager(nil)
	listed := 0

	for pager.More() {
		page, perr := pager.NextPage(ctx)
		if perr != nil {
			t.Fatalf("ListDeleted: %v", perr)
		}

		listed += len(page.Value)
	}

	if listed != 1 {
		t.Errorf("ListDeleted returned %d vaults, want 1", listed)
	}

	// The name is reserved while the vault is soft-deleted.
	status, code := respStatus(t, createVault(ctx, c, "kv-del", nil, nil))
	if status != http.StatusConflict || code != "ConflictError" {
		t.Errorf("create over a deleted name = %d %s, want 409 ConflictError", status, code)
	}

	purge, err := c.BeginPurgeDeleted(ctx, "kv-del", delLocation, nil)
	if err != nil {
		t.Fatalf("BeginPurgeDeleted: %v", err)
	}

	if _, err = purge.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("purge poll: %v", err)
	}

	if _, err = c.GetDeleted(ctx, "kv-del", delLocation, nil); err == nil {
		t.Error("purged vault is still returned by GetDeleted")
	}

	if err = createVault(ctx, c, "kv-del", nil, nil); err != nil {
		t.Errorf("re-create after purge: %v", err)
	}
}

func TestSDKRecoverRestoresDeletedVault(t *testing.T) {
	c := newDeletedVaultsClient(t)
	ctx := context.Background()

	if err := createVault(ctx, c, "kv-rec", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := c.Delete(ctx, delRG, "kv-rec", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if err := createVault(ctx, c, "kv-rec", to.Ptr(armkeyvault.CreateModeRecover), nil); err != nil {
		t.Fatalf("recover: %v", err)
	}

	if _, err := c.Get(ctx, delRG, "kv-rec", nil); err != nil {
		t.Errorf("recovered vault is not live: %v", err)
	}

	if _, err := c.GetDeleted(ctx, "kv-rec", delLocation, nil); err == nil {
		t.Error("recovered vault is still listed as deleted")
	}

	status, _ := respStatus(t, createVault(ctx, c, "kv-none", to.Ptr(armkeyvault.CreateModeRecover), nil))
	if status != http.StatusNotFound {
		t.Errorf("recover of a never-deleted name = %d, want 404", status)
	}
}

func TestSDKPurgeProtectionBlocksPurge(t *testing.T) {
	c := newDeletedVaultsClient(t)
	ctx := context.Background()

	if err := createVault(ctx, c, "kv-pp", nil, to.Ptr(true)); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := c.Delete(ctx, delRG, "kv-pp", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err := c.BeginPurgeDeleted(ctx, "kv-pp", delLocation, nil)
	if err == nil {
		t.Fatal("purging a purge-protected vault must fail")
	}

	if status, code := respStatus(t, err); status != http.StatusConflict || code != "ConflictError" {
		t.Errorf("purge = %d %s, want 409 ConflictError", status, code)
	}

	got, err := c.GetDeleted(ctx, "kv-pp", delLocation, nil)
	if err != nil {
		t.Fatalf("vault vanished after a refused purge: %v", err)
	}

	if pp := got.Properties.PurgeProtectionEnabled; pp == nil || !*pp {
		t.Errorf("purgeProtectionEnabled = %v, want true", pp)
	}
}

// secretGetCode GETs a secret from the vault's data plane and returns the
// status and Key Vault error code.
func secretGetCode(t *testing.T, ts *httptest.Server, vault string) (int, string) {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/"+vault+"/secrets/x?api-version=7.4", nil)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Authorization", "Bearer test")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}

	_ = json.NewDecoder(resp.Body).Decode(&body)

	return resp.StatusCode, body.Error.Code
}

func TestSDKDataPlaneOfDeletedVaultIsGone(t *testing.T) {
	c, ts := newDeletedVaultsEnv(t)
	ctx := context.Background()

	if err := createVault(ctx, c, "kv-dp", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}

	if status, code := secretGetCode(t, ts, "kv-dp"); status != http.StatusNotFound || code != "SecretNotFound" {
		t.Fatalf("live vault, missing secret = %d %s, want 404 SecretNotFound", status, code)
	}

	if _, err := c.Delete(ctx, delRG, "kv-dp", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if status, code := secretGetCode(t, ts, "kv-dp"); status != http.StatusNotFound || code != "VaultNotFound" {
		t.Errorf("deleted vault data plane = %d %s, want 404 VaultNotFound", status, code)
	}
}

// TestSDKDeletedManagedHSMs covers the deleted Managed HSM list that
// `az keyvault list-deleted` reads beside deletedVaults: no Managed HSM is
// emulated, so the list is empty and a named lookup is 404.
func TestSDKDeletedManagedHSMs(t *testing.T) {
	_, ts := newDeletedVaultsEnv(t)
	ctx := context.Background()

	hsms, err := armkeyvault.NewManagedHsmsClient(delSub, sdkconfig.AzureCredential(), delARMOptions(ts))
	if err != nil {
		t.Fatalf("managed HSMs client: %v", err)
	}

	page, err := hsms.NewListDeletedPager(nil).NextPage(ctx)
	if err != nil || len(page.Value) != 0 {
		t.Fatalf("ListDeleted = %v, %v; want an empty list", page.Value, err)
	}

	_, err = hsms.GetDeleted(ctx, "nohsm", delLocation, nil)
	if statusCodeOf(err) != http.StatusNotFound {
		t.Fatalf("GetDeleted(nohsm) = %v, want 404", err)
	}

	// There is no location-level list in the API.
	status, _, _ := certRoundTrip(t, ts.Client(), http.MethodGet, ts.URL+"/subscriptions/"+delSub+
		"/providers/Microsoft.KeyVault/locations/"+delLocation+"/deletedManagedHSMs?api-version=2023-07-01", "")
	if status != http.StatusNotFound {
		t.Fatalf("location-level deletedManagedHSMs list = %d, want 404", status)
	}
}
