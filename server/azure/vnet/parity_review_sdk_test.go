package vnet_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const blobZone = "privatelink.blob.core.windows.net"

// rawGET returns the status and body of a GET under the parity base path.
func rawGET(t *testing.T, ts *httptest.Server, path string) (int, string) {
	t.Helper()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		ts.URL+"/subscriptions/sub-1/resourceGroups/rg-1/providers/"+path+"?api-version=2024-06-01", nil)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

func rawPUT(t *testing.T, ts *httptest.Server, path, body string) (int, string) {
	t.Helper()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		ts.URL+"/subscriptions/sub-1/resourceGroups/rg-1/providers/"+path+"?api-version=2024-06-01", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

// A DNS zone group needs an existing private DNS zone and writes the
// endpoint's A record into it; deleting the group or the endpoint removes it.
func TestZoneGroupWritesEndpointRecord(t *testing.T) {
	p := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Network: p.VNet, PrivateDNS: p.PrivateDNS}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	sn := "Microsoft.Network/virtualNetworks/vn/subnets/pe"
	if code, body := rawPUT(t, ts, sn, `{"properties":{"addressPrefix":"10.0.3.0/24"}}`); code >= 300 {
		t.Fatalf("subnet: %d %s", code, body)
	}

	peBody := `{"location":"eastus","properties":{"subnet":{"id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/` + sn +
		`"},"privateLinkServiceConnections":[{"name":"c","properties":{"privateLinkServiceId":` +
		`"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/stpe1","groupIds":["blob"]}}]}}`
	if code, body := rawPUT(t, ts, "Microsoft.Network/privateEndpoints/pe", peBody); code >= 300 {
		t.Fatalf("endpoint: %d %s", code, body)
	}

	zoneID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/privateDnsZones/" + blobZone
	group := `{"properties":{"privateDnsZoneConfigs":[{"name":"blob","properties":{"privateDnsZoneId":"` + zoneID + `"}}]}}`
	groupPath := "Microsoft.Network/privateEndpoints/pe/privateDnsZoneGroups/default"

	if code, body := rawPUT(t, ts, groupPath, group); code != http.StatusBadRequest || !strings.Contains(body, "InvalidResourceReference") {
		t.Fatalf("group on a missing zone: %d %s", code, body)
	}

	if code, body := rawPUT(t, ts, "Microsoft.Network/privateDnsZones/"+blobZone, `{"location":"global"}`); code >= 300 {
		t.Fatalf("zone: %d %s", code, body)
	}

	code, body := rawPUT(t, ts, groupPath, group)
	if code != http.StatusCreated || !strings.Contains(body, `"recordSetName":"stpe1"`) || !strings.Contains(body, `"ipAddresses":["10.0.3.4"]`) {
		t.Fatalf("group: %d %s", code, body)
	}

	recPath := "Microsoft.Network/privateDnsZones/" + blobZone + "/A/stpe1"
	if code, body := rawGET(t, ts, recPath); code != http.StatusOK || !strings.Contains(body, "10.0.3.4") {
		t.Fatalf("A record: %d %s", code, body)
	}

	del := func(path string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodDelete,
			ts.URL+"/subscriptions/sub-1/resourceGroups/rg-1/providers/"+path+"?api-version=2024-06-01", nil)

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()
	}

	del(groupPath)

	if code, _ := rawGET(t, ts, recPath); code != http.StatusNotFound {
		t.Fatalf("A record after group delete: %d", code)
	}

	if code, body := rawPUT(t, ts, groupPath, group); code != http.StatusCreated {
		t.Fatalf("group again: %d %s", code, body)
	}

	del("Microsoft.Network/privateEndpoints/pe")

	if code, _ := rawGET(t, ts, recPath); code != http.StatusNotFound {
		t.Fatalf("A record after endpoint delete: %d", code)
	}
}

// A VNet PUT whose subnets list drops a subnet a NIC uses is refused with
// ARM's InUseSubnetCannotBeDeleted message, and nothing changes.
func TestVNetPutDroppingInUseSubnet(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	sub := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vn/subnets/s2"
	if code, body := rawPUT(t, ts, "Microsoft.Network/virtualNetworks/vn/subnets/s2", `{"properties":{"addressPrefix":"10.0.2.0/24"}}`); code >= 300 {
		t.Fatalf("subnet: %d %s", code, body)
	}

	nic := `{"location":"eastus","properties":{"ipConfigurations":[{"name":"ipc","properties":{"subnet":{"id":"` + sub + `"}}}]}}`
	if code, body := rawPUT(t, ts, "Microsoft.Network/networkInterfaces/nic", nic); code >= 300 {
		t.Fatalf("nic: %d %s", code, body)
	}

	code, body := rawPUT(t, ts, "Microsoft.Network/virtualNetworks/vn",
		`{"location":"eastus","tags":{"changed":"yes"},"properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},"subnets":[]}}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "InUseSubnetCannotBeDeleted") ||
		!strings.Contains(body, "Subnet s2 is in use by /subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/nic/ipConfigurations/ipc") {
		t.Fatalf("VNet PUT dropping an in-use subnet: %d %s", code, body)
	}

	if _, body := rawGET(t, ts, "Microsoft.Network/virtualNetworks/vn"); strings.Contains(body, "changed") {
		t.Fatalf("refused PUT still changed the VNet: %s", body)
	}
}

// The same PUT is refused when a private endpoint uses the dropped subnet.
func TestVNetPutDroppingSubnetWithPrivateEndpoint(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	vnets, _ := armnetwork.NewVirtualNetworksClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	createTestVNet(t, ctx, vnets, "rg-1", "vn", "10.0.0.0/16")

	sub := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/virtualNetworks/vn/subnets/s2"
	if code, body := rawPUT(t, ts, "Microsoft.Network/virtualNetworks/vn/subnets/s2", `{"properties":{"addressPrefix":"10.0.2.0/24"}}`); code >= 300 {
		t.Fatalf("subnet: %d %s", code, body)
	}

	if code, body := rawPUT(t, ts, "Microsoft.Network/privateEndpoints/pe",
		`{"location":"eastus","properties":{"subnet":{"id":"`+sub+`"}}}`); code >= 300 {
		t.Fatalf("private endpoint: %d %s", code, body)
	}

	code, body := rawPUT(t, ts, "Microsoft.Network/virtualNetworks/vn",
		`{"location":"eastus","tags":{"changed":"yes"},"properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},"subnets":[]}}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "InUseSubnetCannotBeDeleted") ||
		!strings.Contains(body, "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/privateEndpoints/pe") {
		t.Fatalf("VNet PUT dropping a subnet with a private endpoint: %d %s", code, body)
	}

	if _, body := rawGET(t, ts, "Microsoft.Network/virtualNetworks/vn/subnets/s2"); !strings.Contains(body, "10.0.2.0/24") {
		t.Fatalf("refused PUT still dropped the subnet: %s", body)
	}
}

// The Azure-AsyncOperation URL of a PUT names the resource's region.
func TestAsyncOperationUsesResourceRegion(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	var raw *http.Response

	p, err := nsgs.BeginCreateOrUpdate(runtime.WithCaptureResponse(ctx, &raw), "rg-1", "nsg-w",
		armnetwork.SecurityGroup{Location: to.Ptr("westeurope")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	op := raw.Header.Get("Azure-AsyncOperation")
	if !strings.Contains(op, "/locations/westeurope/operationStatuses/") {
		t.Fatalf("Azure-AsyncOperation = %q, want the westeurope region", op)
	}
}
