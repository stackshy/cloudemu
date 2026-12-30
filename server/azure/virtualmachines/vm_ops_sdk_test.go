package virtualmachines_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func opsServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Operations: cloudP.Operations,
	}))
	seedNICs(t, cloudP.VNet, "nic-lin", "nic-win", "nic-reg", "nic-spot", "nic-sz")
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	return ts
}

func opsVMBody(priority armcompute.VirtualMachinePriorityTypes, osType armcompute.OperatingSystemTypes) armcompute.VirtualMachine {
	props := &armcompute.VirtualMachineProperties{
		HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
		StorageProfile: &armcompute.StorageProfile{
			ImageReference: &armcompute.ImageReference{
				Publisher: to.Ptr("Canonical"), Offer: to.Ptr("0001-com-ubuntu-server-jammy"),
				SKU: to.Ptr("22_04-lts"), Version: to.Ptr("latest"),
			},
			OSDisk: &armcompute.OSDisk{
				CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage), OSType: to.Ptr(osType),
			},
		},
		OSProfile: &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
		NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{
			{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/nic-1")},
		}},
	}

	if priority != "" {
		props.Priority = to.Ptr(priority)
	}

	return armcompute.VirtualMachine{Location: to.Ptr("eastus"), Properties: props}
}

// opsCreate creates the VM name, attached to the interface nic-<name>.
func opsCreate(t *testing.T, c *armcompute.VirtualMachinesClient, name string, body armcompute.VirtualMachine) {
	t.Helper()

	nic := body.Properties.NetworkProfile.NetworkInterfaces[0]
	nic.ID = to.Ptr(strings.Replace(*nic.ID, "nic-1", "nic-"+name, 1))

	p, err := c.BeginCreateOrUpdate(context.Background(), "rg-1", name, body, nil)
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}

	if _, err = p.PollUntilDone(context.Background(), &runtime.PollUntilDoneOptions{Frequency: 1}); err != nil {
		t.Fatalf("poll %s: %v", name, err)
	}
}

func respCode(err error) string {
	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.ErrorCode
	}

	return ""
}

func TestSDKVMRunCommand(t *testing.T) {
	ts := opsServer(t)
	c := newSDKClient(t, ts)
	ctx := context.Background()

	opsCreate(t, c, "lin", opsVMBody("", armcompute.OperatingSystemTypesLinux))
	opsCreate(t, c, "win", opsVMBody("", armcompute.OperatingSystemTypesWindows))

	poller, err := c.BeginRunCommand(ctx, "rg-1", "lin", armcompute.RunCommandInput{
		CommandID: to.Ptr("RunShellScript"), Script: []*string{to.Ptr("echo hi")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginRunCommand: %v", err)
	}

	res, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 1})
	if err != nil {
		t.Fatalf("poll runCommand: %v", err)
	}

	if len(res.Value) != 2 || !strings.Contains(*res.Value[0].Message, "[stdout]") {
		t.Fatalf("unexpected runCommand result: %+v", res.Value)
	}

	// Error paths: wrong OS command, missing script, missing VM, stopped VM.
	for name, tc := range map[string]struct {
		vm   string
		in   armcompute.RunCommandInput
		code string
	}{
		"wrong os":       {"lin", armcompute.RunCommandInput{CommandID: to.Ptr("RunPowerShellScript"), Script: []*string{to.Ptr("x")}}, "InvalidParameter"},
		"missing script": {"lin", armcompute.RunCommandInput{CommandID: to.Ptr("RunShellScript")}, "InvalidParameter"},
		"missing id":     {"lin", armcompute.RunCommandInput{}, "InvalidParameter"},
		"missing vm":     {"nope", armcompute.RunCommandInput{CommandID: to.Ptr("RunShellScript"), Script: []*string{to.Ptr("x")}}, "ResourceNotFound"},
	} {
		if _, err := c.BeginRunCommand(ctx, "rg-1", tc.vm, tc.in, nil); respCode(err) != tc.code {
			t.Errorf("%s: want %s, got %v", name, tc.code, err)
		}
	}

	if _, err := c.BeginPowerOff(ctx, "rg-1", "lin", nil); err != nil {
		t.Fatal(err)
	}

	_, err = c.BeginRunCommand(ctx, "rg-1", "lin", armcompute.RunCommandInput{
		CommandID: to.Ptr("RunShellScript"), Script: []*string{to.Ptr("x")},
	}, nil)
	if respCode(err) != "OperationNotAllowed" {
		t.Errorf("stopped VM: want OperationNotAllowed, got %v", err)
	}

	wp, err := c.BeginRunCommand(ctx, "rg-1", "win", armcompute.RunCommandInput{
		CommandID: to.Ptr("RunPowerShellScript"), Script: []*string{to.Ptr("Get-Date")},
	}, nil)
	if err != nil {
		t.Fatalf("windows runCommand: %v", err)
	}

	if _, err = wp.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestSDKVMReapplyAssessPatchesSimulateEviction(t *testing.T) {
	ts := opsServer(t)
	c := newSDKClient(t, ts)
	ctx := context.Background()

	opsCreate(t, c, "reg", opsVMBody("", armcompute.OperatingSystemTypesLinux))
	opsCreate(t, c, "spot", opsVMBody(armcompute.VirtualMachinePriorityTypesSpot, armcompute.OperatingSystemTypesLinux))

	rp, err := c.BeginReapply(ctx, "rg-1", "reg", nil)
	if err != nil {
		t.Fatalf("BeginReapply: %v", err)
	}

	if _, err = rp.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 1}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.BeginReapply(ctx, "rg-1", "missing", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("reapply missing: %v", err)
	}

	ap, err := c.BeginAssessPatches(ctx, "rg-1", "reg", nil)
	if err != nil {
		t.Fatalf("BeginAssessPatches: %v", err)
	}

	ar, err := ap.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 1})
	if err != nil {
		t.Fatal(err)
	}

	if ar.Status == nil || *ar.Status != armcompute.PatchOperationStatusSucceeded {
		t.Fatalf("unexpected assess result: %+v", ar)
	}

	if _, err = c.SimulateEviction(ctx, "rg-1", "reg", nil); respCode(err) != "OperationNotAllowed" {
		t.Errorf("simulateEviction on regular VM: %v", err)
	}

	if _, err = c.SimulateEviction(ctx, "rg-1", "spot", nil); err != nil {
		t.Fatalf("simulateEviction on spot VM: %v", err)
	}

	iv, err := c.InstanceView(ctx, "rg-1", "spot", nil)
	if err != nil {
		t.Fatal(err)
	}

	var power string

	for _, s := range iv.Statuses {
		if strings.HasPrefix(*s.Code, "PowerState/") {
			power = *s.Code
		}
	}

	if power != "PowerState/deallocated" {
		t.Errorf("evicted spot VM power state = %q, want deallocated", power)
	}

	// A deallocated VM can no longer be evicted.
	if _, err = c.SimulateEviction(ctx, "rg-1", "spot", nil); respCode(err) != "OperationNotAllowed" {
		t.Errorf("second eviction: %v", err)
	}
}

func TestSDKVMSizesAndSKUs(t *testing.T) {
	ts := opsServer(t)
	opts := sdkClientOptions(ts)
	ctx := context.Background()

	vmc := newSDKClient(t, ts)
	opsCreate(t, vmc, "sz", opsVMBody("", armcompute.OperatingSystemTypesLinux))

	var perVM int

	pager := vmc.NewListAvailableSizesPager("rg-1", "sz", nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		perVM += len(page.Value)
	}

	if perVM == 0 {
		t.Fatal("per-VM vmSizes empty")
	}

	pager = vmc.NewListAvailableSizesPager("rg-1", "missing", nil)
	if _, err := pager.NextPage(ctx); respCode(err) != "ResourceNotFound" {
		t.Errorf("vmSizes on missing VM: %v", err)
	}

	sizes, err := armcompute.NewVirtualMachineSizesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	var found bool

	sp := sizes.NewListPager("eastus", nil)
	for sp.More() {
		page, err := sp.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, s := range page.Value {
			if *s.Name == "Standard_D2s_v3" && *s.NumberOfCores == 2 && *s.MemoryInMB == 8192 {
				found = true
			}
		}
	}

	if !found {
		t.Error("Standard_D2s_v3 missing from location vmSizes")
	}

	skus, err := armcompute.NewResourceSKUsClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	kp := skus.NewListPager(&armcompute.ResourceSKUsClientListOptions{Filter: to.Ptr("location eq 'westus2'")})

	var vmSKUs int

	for kp.More() {
		page, err := kp.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, s := range page.Value {
			if *s.ResourceType == "virtualMachines" {
				vmSKUs++

				if *s.Locations[0] != "westus2" {
					t.Errorf("sku location = %s, want westus2", *s.Locations[0])
				}
			}
		}
	}

	if vmSKUs == 0 {
		t.Error("no virtualMachines skus")
	}
}

func TestSDKVMImageCatalog(t *testing.T) {
	ts := opsServer(t)
	ctx := context.Background()

	c, err := armcompute.NewVirtualMachineImagesClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	pubs, err := c.ListPublishers(ctx, "eastus", nil)
	if err != nil {
		t.Fatal(err)
	}

	names := map[string]bool{}
	for _, p := range pubs.VirtualMachineImageResourceArray {
		names[*p.Name] = true
	}

	for _, want := range []string{"Canonical", "MicrosoftWindowsServer", "RedHat", "Debian"} {
		if !names[want] {
			t.Errorf("publisher %s missing", want)
		}
	}

	offers, err := c.ListOffers(ctx, "eastus", "Canonical", nil)
	if err != nil || len(offers.VirtualMachineImageResourceArray) == 0 {
		t.Fatalf("offers: %v", err)
	}

	skus, err := c.ListSKUs(ctx, "eastus", "Canonical", "0001-com-ubuntu-server-jammy", nil)
	if err != nil || len(skus.VirtualMachineImageResourceArray) == 0 {
		t.Fatalf("skus: %v", err)
	}

	vers, err := c.List(ctx, "eastus", "Canonical", "0001-com-ubuntu-server-jammy", "22_04-lts", nil)
	if err != nil || len(vers.VirtualMachineImageResourceArray) == 0 {
		t.Fatalf("versions: %v", err)
	}

	v := *vers.VirtualMachineImageResourceArray[0].Name

	img, err := c.Get(ctx, "eastus", "Canonical", "0001-com-ubuntu-server-jammy", "22_04-lts", v, nil)
	if err != nil {
		t.Fatal(err)
	}

	if *img.Properties.OSDiskImage.OperatingSystem != armcompute.OperatingSystemTypesLinux {
		t.Errorf("os = %v", *img.Properties.OSDiskImage.OperatingSystem)
	}

	if _, err = c.ListOffers(ctx, "eastus", "NoSuchPublisher", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("unknown publisher: %v", err)
	}

	if _, err = c.Get(ctx, "eastus", "Canonical", "0001-com-ubuntu-server-jammy", "22_04-lts", "0.0.0", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("unknown version: %v", err)
	}
}

func TestSDKVMImageVersionsOrderAndTop(t *testing.T) {
	ts := opsServer(t)

	c, err := armcompute.NewVirtualMachineImagesClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.List(context.Background(), "eastus", "Canonical", "0001-com-ubuntu-server-jammy", "22_04-lts",
		&armcompute.VirtualMachineImagesClientListOptions{Orderby: to.Ptr("name desc"), Top: to.Ptr[int32](1)})
	if err != nil {
		t.Fatal(err)
	}

	if got := res.VirtualMachineImageResourceArray; len(got) != 1 || *got[0].Name != "22.04.202403010" {
		t.Errorf("latest = %+v, want 22.04.202403010", got)
	}
}

func TestSDKVMExtensionImageCatalog(t *testing.T) {
	ts := opsServer(t)
	ctx := context.Background()

	c, err := armcompute.NewVirtualMachineExtensionImagesClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	types, err := c.ListTypes(ctx, "eastus", "Microsoft.Azure.Extensions", nil)
	if err != nil || len(types.VirtualMachineExtensionImageArray) == 0 {
		t.Fatalf("types: %v", err)
	}

	var customScript bool
	for _, img := range types.VirtualMachineExtensionImageArray {
		if *img.Name == "CustomScript" {
			customScript = true

			if *img.Properties.OperatingSystem != "Linux" || *img.Properties.ComputeRole != "IaaS" {
				t.Errorf("CustomScript properties = %+v", img.Properties)
			}
		}
	}

	if !customScript {
		t.Error("CustomScript type missing from Microsoft.Azure.Extensions")
	}

	versions, err := c.ListVersions(ctx, "eastus", "Microsoft.Azure.Extensions", "CustomScript", nil)
	if err != nil || len(versions.VirtualMachineExtensionImageArray) == 0 {
		t.Fatalf("versions: %v", err)
	}

	latest := *versions.VirtualMachineExtensionImageArray[len(versions.VirtualMachineExtensionImageArray)-1].Name
	if latest != "2.1.10" {
		t.Errorf("latest version = %s, want 2.1.10", latest)
	}

	img, err := c.Get(ctx, "eastus", "Microsoft.Azure.Extensions", "CustomScript", latest, nil)
	if err != nil {
		t.Fatal(err)
	}

	if *img.Name != latest || *img.Properties.OperatingSystem != "Linux" {
		t.Errorf("get = %+v properties %+v", img, img.Properties)
	}

	// The publisher list the az CLI reads before it asks for extension types
	// includes the extension publishers.
	imgClient, err := armcompute.NewVirtualMachineImagesClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	pubs, err := imgClient.ListPublishers(ctx, "eastus", nil)
	if err != nil {
		t.Fatalf("publishers: %v", err)
	}

	var extPublisher bool
	for _, p := range pubs.VirtualMachineImageResourceArray {
		if *p.Name == "Microsoft.Azure.Extensions" {
			extPublisher = true
		}
	}

	if !extPublisher {
		t.Error("Microsoft.Azure.Extensions missing from the publisher list")
	}

	// A version entry carries the properties of its image and the catalog
	// spelling of the type in its id, whatever case the request used.
	first := versions.VirtualMachineExtensionImageArray[0]
	if *first.Name != "2.0.0" || *first.Properties.OperatingSystem != "Linux" ||
		!strings.Contains(*first.ID, "/Types/CustomScript/Versions/2.0.0") {
		t.Errorf("first version = %+v, want 2.0.0 Linux with id .../Types/CustomScript/Versions/2.0.0", first)
	}

	latestOne, err := c.ListVersions(ctx, "eastus", "Microsoft.Azure.Extensions", "customscript",
		&armcompute.VirtualMachineExtensionImagesClientListVersionsOptions{Orderby: to.Ptr("name desc"), Top: to.Ptr[int32](1)})
	if err != nil {
		t.Fatalf("latest version: %v", err)
	}

	if got := latestOne.VirtualMachineExtensionImageArray; len(got) != 1 || *got[0].Name != "2.1.10" {
		t.Errorf("$orderby=name desc&$top=1 = %+v, want 2.1.10", got)
	}

	if _, err = c.ListTypes(ctx, "eastus", "Canonical", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("unknown publisher: %v", err)
	}

	if _, err = c.ListVersions(ctx, "eastus", "Microsoft.Azure.Extensions", "NoSuchType", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("unknown type: %v", err)
	}

	if _, err = c.Get(ctx, "eastus", "Microsoft.Azure.Extensions", "CustomScript", "0.0.1", nil); respCode(err) != "ResourceNotFound" {
		t.Errorf("unknown version: %v", err)
	}
}

func doSlash(t *testing.T, ts *httptest.Server, method, url, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

// TestDoubleSlashAvailabilitySetGet runs against the full server, with the
// provider catalog, locks and resource groups connected, so the api-version
// check and the lock check see the same path as the handler.
func TestDoubleSlashAvailabilitySetGet(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Operations: cloudP.Operations,
		RPRegistration: cloudP.RPRegistration, ManagementLocks: cloudP.ManagementLocks,
	}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	ensureRG(t, ts, "sub-1", "rg-1")

	sets, err := armcompute.NewAvailabilitySetsClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	if _, err = sets.CreateOrUpdate(ctx, "rg-1", "aset-1", armcompute.AvailabilitySet{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatalf("create availability set: %v", err)
	}

	base := ts.URL + "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute//availabilitySets/aset-1"

	status, body := doSlash(t, ts, http.MethodGet, base+"?api-version=2024-07-01", "")
	if status != http.StatusOK || !strings.Contains(body, "aset-1") {
		t.Fatalf("GET with double slash = %d %s, want 200 with the set", status, body)
	}

	// A read-only lock still refuses a delete whose path has a double slash:
	// the lock check must see the resource, not answer 404 for the path.
	lockURL := ts.URL + "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/availabilitySets/aset-1" +
		"/providers/Microsoft.Authorization/locks/lock-1?api-version=2020-05-01"

	if status, body = doSlash(t, ts, http.MethodPut, lockURL, `{"properties":{"level":"CanNotDelete"}}`); status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("create lock = %d %s", status, body)
	}

	if status, body = doSlash(t, ts, http.MethodDelete, base+"?api-version=2024-07-01", ""); status != http.StatusConflict || !strings.Contains(body, "ScopeLocked") {
		t.Fatalf("DELETE with double slash under a lock = %d %s, want 409 ScopeLocked", status, body)
	}

	if status, body = doSlash(t, ts, http.MethodDelete, lockURL, ""); status != http.StatusOK && status != http.StatusNoContent {
		t.Fatalf("delete lock = %d %s", status, body)
	}

	if status, body = doSlash(t, ts, http.MethodDelete, base+"?api-version=2024-07-01", ""); status != http.StatusOK && status != http.StatusNoContent {
		t.Fatalf("DELETE with double slash = %d %s, want 200 or 204", status, body)
	}
}
