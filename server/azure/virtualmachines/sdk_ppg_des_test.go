package virtualmachines_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const ppgSub = "sub-1"

func newPlacementServer(t *testing.T) (*httptest.Server, *azureprovider.Provider) {
	t.Helper()

	p := cloudemu.NewAzure(config.WithAzureSubscriptions(ppgSub))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, ppgSub, "rg-1")

	return ts, p
}

// wantARMError asserts err is an ARM error with the given status and code.
func wantARMError(t *testing.T, err error, status int, code string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("want ARM error %d %s, got %v", status, code, err)
	}

	if re.StatusCode != status || re.ErrorCode != code {
		t.Fatalf("got %d %s, want %d %s", re.StatusCode, re.ErrorCode, status, code)
	}
}

func TestSDKProximityPlacementGroupLifecycle(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()

	client, err := armcompute.NewProximityPlacementGroupsClient(ppgSub, sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	created, err := client.CreateOrUpdate(ctx, "rg-1", "ppg-1", armcompute.ProximityPlacementGroup{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("prod"), "team": to.Ptr("a")},
		Zones:    []*string{to.Ptr("1")},
		Properties: &armcompute.ProximityPlacementGroupProperties{
			ProximityPlacementGroupType: to.Ptr(armcompute.ProximityPlacementGroupTypeUltra),
			Intent:                      &armcompute.ProximityPlacementGroupPropertiesIntent{VMSizes: []*string{to.Ptr("Standard_D2s_v3")}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}

	wantID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/proximityPlacementGroups/ppg-1"
	if *created.ID != wantID || *created.Type != "Microsoft.Compute/proximityPlacementGroups" {
		t.Errorf("id/type = %s / %s", *created.ID, *created.Type)
	}

	if *created.Properties.ProximityPlacementGroupType != armcompute.ProximityPlacementGroupTypeUltra ||
		len(created.Zones) != 1 || *created.Properties.Intent.VMSizes[0] != "Standard_D2s_v3" {
		t.Errorf("created = %+v", created.ProximityPlacementGroup)
	}

	got, err := client.Get(ctx, "rg-1", "ppg-1", &armcompute.ProximityPlacementGroupsClientGetOptions{
		IncludeColocationStatus: to.Ptr("true"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if got.Properties.ColocationStatus == nil || *got.Properties.ColocationStatus.Code != "ColocationStatus/Aligned" {
		t.Errorf("colocationStatus = %+v", got.Properties.ColocationStatus)
	}

	plain, err := client.Get(ctx, "rg-1", "ppg-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if plain.Properties.ColocationStatus != nil {
		t.Error("colocationStatus returned without includeColocationStatus")
	}

	// Update replaces the tag set.
	updated, err := client.Update(ctx, "rg-1", "ppg-1", armcompute.ProximityPlacementGroupUpdate{
		Tags: map[string]*string{"env": to.Ptr("dev")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(updated.Tags) != 1 || *updated.Tags["env"] != "dev" {
		t.Errorf("tags after update = %v, want only env=dev", updated.Tags)
	}

	if *updated.Properties.ProximityPlacementGroupType != armcompute.ProximityPlacementGroupTypeUltra {
		t.Error("update changed the group type")
	}

	assertPPGCount(ctx, t, client, 1)

	if _, err = client.Delete(ctx, "rg-1", "ppg-1", nil); err != nil {
		t.Fatal(err)
	}

	_, err = client.Get(ctx, "rg-1", "ppg-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	// A repeated delete is idempotent.
	if _, err = client.Delete(ctx, "rg-1", "ppg-1", nil); err != nil {
		t.Errorf("second delete: %v", err)
	}

	_, err = client.CreateOrUpdate(ctx, "rg-1", "bad", armcompute.ProximityPlacementGroup{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.ProximityPlacementGroupProperties{
			ProximityPlacementGroupType: to.Ptr(armcompute.ProximityPlacementGroupType("Weird")),
		},
	}, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = client.CreateOrUpdate(ctx, "rg-1", "noloc", armcompute.ProximityPlacementGroup{}, nil)
	wantARMError(t, err, http.StatusBadRequest, "LocationRequired")
}

func assertPPGCount(ctx context.Context, t *testing.T, c *armcompute.ProximityPlacementGroupsClient, want int) {
	t.Helper()

	var byRG, bySub int

	for pg := c.NewListByResourceGroupPager("rg-1", nil); pg.More(); {
		page, err := pg.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		byRG += len(page.Value)
	}

	for pg := c.NewListBySubscriptionPager(nil); pg.More(); {
		page, err := pg.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		bySub += len(page.Value)
	}

	if byRG != want || bySub != want {
		t.Errorf("list counts rg=%d sub=%d, want %d", byRG, bySub, want)
	}
}

// TestSDKProximityPlacementGroupMembership covers the VM and availability set
// references to a group: they must resolve, they show up on the group, and a
// group in use cannot be deleted.
func TestSDKProximityPlacementGroupMembership(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	ppgs, _ := armcompute.NewProximityPlacementGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	sets, _ := armcompute.NewAvailabilitySetsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	vms := newSDKClient(t, ts)

	ppg, err := ppgs.CreateOrUpdate(ctx, "rg-1", "ppg-1", armcompute.ProximityPlacementGroup{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	west, err := ppgs.CreateOrUpdate(ctx, "rg-1", "ppg-west", armcompute.ProximityPlacementGroup{Location: to.Ptr("westeurope")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	missing := strings.Replace(*ppg.ID, "ppg-1", "nope", 1)

	nics, err := armnetwork.NewInterfacesClient(ppgSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	for i, nic := range []string{"nic-a", "nic-spaced", "nic-1"} {
		createSDKNIC(t, nics, nic, "10.0.0."+string(rune('4'+i)))
	}

	vmWith := func(ref *string, nic string) armcompute.VirtualMachine {
		return armcompute.VirtualMachine{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.VirtualMachineProperties{HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
				StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest")}},
				OSProfile:      &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
				NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/" + nic)}}},

				ProximityPlacementGroup: &armcompute.SubResource{ID: ref},
			},
		}
	}

	_, err = vms.BeginCreateOrUpdate(ctx, "rg-1", "vm-missing", vmWith(&missing, "nic-a"), nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	_, err = vms.BeginCreateOrUpdate(ctx, "rg-1", "vm-west", vmWith(west.ID, "nic-a"), nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	// ARM compares regions ignoring case and spaces: "West Europe" is westeurope.
	spaced := vmWith(west.ID, "nic-spaced")
	spaced.Location = to.Ptr("West Europe")

	if _, err = vms.BeginCreateOrUpdate(ctx, "rg-1", "vm-spaced", spaced, nil); err != nil {
		t.Fatalf("VM in 'West Europe' with a westeurope group: %v", err)
	}

	_, err = sets.CreateOrUpdate(ctx, "rg-1", "as-missing", armcompute.AvailabilitySet{
		Location:   to.Ptr("eastus"),
		Properties: &armcompute.AvailabilitySetProperties{ProximityPlacementGroup: &armcompute.SubResource{ID: &missing}},
	}, nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	if _, err = sets.CreateOrUpdate(ctx, "rg-1", "as-1", armcompute.AvailabilitySet{
		Location:   to.Ptr("eastus"),
		Properties: &armcompute.AvailabilitySetProperties{ProximityPlacementGroup: &armcompute.SubResource{ID: ppg.ID}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	poller, err := vms.BeginCreateOrUpdate(ctx, "rg-1", "vm-1", vmWith(ppg.ID, "nic-1"), nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10}); err != nil {
		t.Fatal(err)
	}

	got, err := ppgs.Get(ctx, "rg-1", "ppg-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Properties.VirtualMachines) != 1 || len(got.Properties.AvailabilitySets) != 1 {
		t.Fatalf("members vms=%d sets=%d, want 1 each", len(got.Properties.VirtualMachines), len(got.Properties.AvailabilitySets))
	}

	_, err = ppgs.Delete(ctx, "rg-1", "ppg-1", nil)
	wantARMError(t, err, http.StatusConflict, "OperationNotAllowed")

	delVM, err := vms.BeginDelete(ctx, "rg-1", "vm-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = delVM.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10}); err != nil {
		t.Fatal(err)
	}

	_, err = ppgs.Delete(ctx, "rg-1", "ppg-1", nil)
	wantARMError(t, err, http.StatusConflict, "OperationNotAllowed")

	if _, err = sets.Delete(ctx, "rg-1", "as-1", nil); err != nil {
		t.Fatal(err)
	}

	if _, err = ppgs.Delete(ctx, "rg-1", "ppg-1", nil); err != nil {
		t.Errorf("delete of an unused group: %v", err)
	}
}

func seedKey(t *testing.T, p *azureprovider.Provider, vault, name string) string {
	t.Helper()

	key, err := p.KeyVault.CreateKey(context.Background(), vault, name, &secretsdriver.KVCreateKeyParams{Kty: "RSA", KeySize: 2048})
	if err != nil {
		t.Fatal(err)
	}

	return key.Version
}

func TestSDKDiskEncryptionSetLifecycle(t *testing.T) {
	ts, p := newPlacementServer(t)
	ctx := context.Background()

	client, err := armcompute.NewDiskEncryptionSetsClient(ppgSub, sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	version := seedKey(t, p, "kv1", "key1")
	keyURL := "https://kv1.vault.azure.net/keys/key1/" + version
	vaultID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.KeyVault/vaults/kv1"

	create := func(name string, props armcompute.EncryptionSetProperties) error {
		poller, bErr := client.BeginCreateOrUpdate(ctx, "rg-1", name, armcompute.DiskEncryptionSet{
			Location:   to.Ptr("eastus"),
			Tags:       map[string]*string{"env": to.Ptr("prod"), "team": to.Ptr("a")},
			Identity:   &armcompute.EncryptionSetIdentity{Type: to.Ptr(armcompute.DiskEncryptionSetIdentityTypeSystemAssigned)},
			Properties: &props,
		}, nil)
		if bErr != nil {
			return bErr
		}

		_, bErr = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10})

		return bErr
	}

	active := &armcompute.KeyForDiskEncryptionSet{KeyURL: &keyURL, SourceVault: &armcompute.SourceVault{ID: &vaultID}}

	if err = create("des-1", armcompute.EncryptionSetProperties{
		ActiveKey:      active,
		EncryptionType: to.Ptr(armcompute.DiskEncryptionSetTypeEncryptionAtRestWithCustomerKey),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "des-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if *got.Type != "Microsoft.Compute/diskEncryptionSets" || *got.Properties.ProvisioningState != "Succeeded" {
		t.Errorf("type/state = %s / %s", *got.Type, *got.Properties.ProvisioningState)
	}

	if got.Identity == nil || got.Identity.PrincipalID == nil || got.Identity.TenantID == nil ||
		*got.Identity.PrincipalID == "" || *got.Identity.TenantID == "" {
		t.Fatalf("system-assigned identity has no principalId/tenantId: %+v", got.Identity)
	}

	if *got.Properties.ActiveKey.KeyURL != keyURL || *got.Properties.ActiveKey.SourceVault.ID != vaultID ||
		*got.Properties.EncryptionType != armcompute.DiskEncryptionSetTypeEncryptionAtRestWithCustomerKey {
		t.Errorf("properties = %+v", got.Properties)
	}

	// The principal id is stable across reads.
	again, _ := client.Get(ctx, "rg-1", "des-1", nil)
	if *again.Identity.PrincipalID != *got.Identity.PrincipalID {
		t.Error("principalId changed between reads")
	}

	// Update replaces tags and keeps the key.
	poller, err := client.BeginUpdate(ctx, "rg-1", "des-1", armcompute.DiskEncryptionSetUpdate{
		Tags: map[string]*string{"env": to.Ptr("dev")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	upd, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10})
	if err != nil {
		t.Fatal(err)
	}

	if len(upd.Tags) != 1 || *upd.Tags["env"] != "dev" || *upd.Properties.ActiveKey.KeyURL != keyURL {
		t.Errorf("after update tags=%v key=%v", upd.Tags, upd.Properties.ActiveKey)
	}

	var byRG, bySub int

	for pg := client.NewListByResourceGroupPager("rg-1", nil); pg.More(); {
		page, pErr := pg.NextPage(ctx)
		if pErr != nil {
			t.Fatal(pErr)
		}

		byRG += len(page.Value)
	}

	for pg := client.NewListPager(nil); pg.More(); {
		page, pErr := pg.NextPage(ctx)
		if pErr != nil {
			t.Fatal(pErr)
		}

		bySub += len(page.Value)
	}

	if byRG != 1 || bySub != 1 {
		t.Errorf("list counts rg=%d sub=%d, want 1", byRG, bySub)
	}

	assoc := client.NewListAssociatedResourcesPager("rg-1", "des-1", nil)
	if page, aErr := assoc.NextPage(ctx); aErr != nil || len(page.Value) != 0 {
		t.Errorf("associated resources = %v, %v", page.Value, aErr)
	}

	del, err := client.BeginDelete(ctx, "rg-1", "des-1", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = del.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10}); err != nil {
		t.Fatal(err)
	}

	_, err = client.Get(ctx, "rg-1", "des-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

func TestSDKDiskEncryptionSetKeyValidation(t *testing.T) {
	ts, p := newPlacementServer(t)
	ctx := context.Background()

	client, err := armcompute.NewDiskEncryptionSetsClient(ppgSub, sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	version := seedKey(t, p, "kv1", "key1")

	put := func(keyURL, vaultID string, rotate bool) error {
		key := &armcompute.KeyForDiskEncryptionSet{KeyURL: &keyURL}
		if vaultID != "" {
			key.SourceVault = &armcompute.SourceVault{ID: &vaultID}
		}

		poller, bErr := client.BeginCreateOrUpdate(ctx, "rg-1", "des-v", armcompute.DiskEncryptionSet{
			Location: to.Ptr("eastus"),
			Identity: &armcompute.EncryptionSetIdentity{Type: to.Ptr(armcompute.DiskEncryptionSetIdentityTypeSystemAssigned)},
			Properties: &armcompute.EncryptionSetProperties{
				ActiveKey: key, RotationToLatestKeyVersionEnabled: &rotate,
			},
		}, nil)
		if bErr != nil {
			return bErr
		}

		_, bErr = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10})

		return bErr
	}

	base := "https://kv1.vault.azure.net/keys/key1"

	wantARMError(t, put(base+"/deadbeef", "", false), http.StatusBadRequest, "InvalidParameter")
	wantARMError(t, put("https://kv1.vault.azure.net/keys/nokey/"+version, "", false), http.StatusBadRequest, "InvalidParameter")
	wantARMError(t, put(base, "", false), http.StatusBadRequest, "InvalidParameter")
	wantARMError(t, put("not a url", "", false), http.StatusBadRequest, "InvalidParameter")
	wantARMError(t, put(base+"/"+version,
		"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.KeyVault/vaults/other", false),
		http.StatusBadRequest, "InvalidParameter")

	// The bare-host form of a local server's key URL names the vault in its path.
	if err = put("https://127.0.0.1:8768/kv1/keys/key1/"+version, "", false); err != nil {
		t.Fatalf("bare-host key URL: %v", err)
	}

	wantARMError(t, put("https://127.0.0.1:8768/kv1/keys/nokey/"+version, "", false), http.StatusBadRequest, "InvalidParameter")

	// A versionless key URL is accepted only when the set follows the latest
	// version, and is reported at the current version.
	if err = put(base, "", true); err != nil {
		t.Fatalf("versionless with rotation: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "des-v", nil)
	if err != nil {
		t.Fatal(err)
	}

	if *got.Properties.ActiveKey.KeyURL != base+"/"+version || !*got.Properties.RotationToLatestKeyVersionEnabled {
		t.Errorf("active key = %s", *got.Properties.ActiveKey.KeyURL)
	}

	// After the key rotates, the set reports the new version.
	rotated, err := p.KeyVault.RotateKey(ctx, "kv1", "key1")
	if err != nil {
		t.Fatal(err)
	}

	got, _ = client.Get(ctx, "rg-1", "des-v", nil)
	if *got.Properties.ActiveKey.KeyURL != base+"/"+rotated.Version {
		t.Errorf("active key after rotation = %s, want version %s", *got.Properties.ActiveKey.KeyURL, rotated.Version)
	}

	// A set needs an activeKey and a location.
	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "des-nokey", armcompute.DiskEncryptionSet{
		Location: to.Ptr("eastus"), Properties: &armcompute.EncryptionSetProperties{},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")
}

// TestPlacementResourcesDieWithResourceGroup checks the resource group cascade
// for both resource types.
func TestPlacementResourcesDieWithResourceGroup(t *testing.T) {
	ts, p := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	ppgs, _ := armcompute.NewProximityPlacementGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	dess, _ := armcompute.NewDiskEncryptionSetsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	if _, err := ppgs.CreateOrUpdate(ctx, "rg-1", "ppg-1", armcompute.ProximityPlacementGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	version := seedKey(t, p, "kv1", "key1")
	keyURL := "https://kv1.vault.azure.net/keys/key1/" + version

	poller, err := dess.BeginCreateOrUpdate(ctx, "rg-1", "des-1", armcompute.DiskEncryptionSet{
		Location:   to.Ptr("eastus"),
		Properties: &armcompute.EncryptionSetProperties{ActiveKey: &armcompute.KeyForDiskEncryptionSet{KeyURL: &keyURL}},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10})
	}

	if err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete,
		ts.URL+"/subscriptions/sub-1/resourcegroups/rg-1?api-version=2021-04-01", http.NoBody)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	resp.Body.Close()

	ensureRG(t, ts, ppgSub, "rg-1")

	if _, err = ppgs.Get(ctx, "rg-1", "ppg-1", nil); err == nil {
		t.Error("proximity placement group survived its resource group")
	}

	if _, err = dess.Get(ctx, "rg-1", "des-1", nil); err == nil {
		t.Error("disk encryption set survived its resource group")
	}
}
