package azure_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var (
	errPreconditionAnswer = errors.New("wrong answer to a failed precondition")
	errPreconditionSetup  = errors.New("setup")
)

const (
	fpSub = "11111111-2222-3333-4444-555555555555"
	fpRG  = "fp-rg"
	fpLoc = "eastus"

	fpNetwork = "/subscriptions/" + fpSub + "/resourceGroups/" + fpRG + "/providers/Microsoft.Network"
)

// preconditionSite is a refused call of one API and the answer Azure documents
// for it: 412 for a stale etag, and for a state that forbids the call 409
// Conflict or the resource provider's own code.
type preconditionSite struct {
	name   string
	status int
	code   string
	call   func(ctx context.Context, opts *arm.ClientOptions) error
}

// TestFailedPreconditionSites: every API answers a refused state change and a
// stale etag with its own documented status and code.
func TestFailedPreconditionSites(t *testing.T) {
	for _, site := range []preconditionSite{
		{"compute/attach-disk-of-another-vm", http.StatusConflict, "ConflictingUserInput", computeAttachForeignDisk},
		{"compute/delete-attached-disk", http.StatusConflict, "OperationNotAllowed", computeDeleteAttachedDisk},
		{"dns/create-only-record-exists", http.StatusPreconditionFailed, "PreconditionFailed", dnsCreateOnly},
		{"dns/stale-record-etag", http.StatusPreconditionFailed, "PreconditionFailed", dnsStaleRecord},
		{"network/nat-gateway-with-used-public-ip", http.StatusBadRequest, "PublicIPAddressInUse", networkNATGatewayUsedPublicIP},
		{"network/subnet-in-use", http.StatusBadRequest, "InUseSubnetCannotBeDeleted", networkSubnetInUse},
		{"web/plan-in-use", http.StatusConflict, "Conflict", webPlanInUse},
	} {
		t.Run(site.name, func(t *testing.T) {
			if err := site.check(t); err != nil {
				t.Error(err)
			}
		})
	}
}

func (s preconditionSite) check(t *testing.T) error {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAccountID(fpSub))))
	t.Cleanup(ts.Close)

	opts := sdkconfig.AzureClientOptions(ts.URL, ts.Client())

	groups, err := armresources.NewResourceGroupsClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	if _, err := groups.CreateOrUpdate(t.Context(), fpRG, armresources.ResourceGroup{Location: to.Ptr(fpLoc)}, nil); err != nil {
		return setup(err)
	}

	err = s.call(t.Context(), opts)

	var re *azcore.ResponseError
	if !errors.As(err, &re) {
		return fmt.Errorf("%w: %w, want an azcore.ResponseError", errPreconditionAnswer, err)
	}

	if re.StatusCode != s.status || re.ErrorCode != s.code {
		return fmt.Errorf("%w: status %d %q, want %d %q", errPreconditionAnswer, re.StatusCode, re.ErrorCode, s.status, s.code)
	}

	return nil
}

// setup reports a failed preparation. It does not wrap err, so a ResponseError
// in it never reads as the answer of the refused call.
func setup(err error) error { return fmt.Errorf("%w: %s", errPreconditionSetup, err.Error()) }

// done waits for the operation a Begin call started.
func done[T any](ctx context.Context, poller *runtime.Poller[T], err error) error {
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})

	return err
}

func dnsRecord(ctx context.Context, opts *arm.ClientOptions) (*armdns.RecordSetsClient, armdns.RecordSet, error) {
	set := armdns.RecordSet{Properties: &armdns.RecordSetProperties{
		TTL: to.Ptr[int64](60), ARecords: []*armdns.ARecord{{IPv4Address: to.Ptr("10.0.0.1")}},
	}}

	factory, err := armdns.NewClientFactory(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return nil, set, setup(err)
	}

	zone := armdns.Zone{Location: to.Ptr("global")}
	if _, err := factory.NewZonesClient().CreateOrUpdate(ctx, fpRG, "fp.example.com", zone, nil); err != nil {
		return nil, set, setup(err)
	}

	records := factory.NewRecordSetsClient()
	if _, err := records.CreateOrUpdate(ctx, fpRG, "fp.example.com", "www", armdns.RecordTypeA, set, nil); err != nil {
		return nil, set, setup(err)
	}

	return records, set, nil
}

func dnsStaleRecord(ctx context.Context, opts *arm.ClientOptions) error {
	records, set, err := dnsRecord(ctx, opts)
	if err != nil {
		return err
	}

	_, err = records.CreateOrUpdate(ctx, fpRG, "fp.example.com", "www", armdns.RecordTypeA, set,
		&armdns.RecordSetsClientCreateOrUpdateOptions{IfMatch: to.Ptr("stale")})

	return err
}

func dnsCreateOnly(ctx context.Context, opts *arm.ClientOptions) error {
	records, set, err := dnsRecord(ctx, opts)
	if err != nil {
		return err
	}

	_, err = records.CreateOrUpdate(ctx, fpRG, "fp.example.com", "www", armdns.RecordTypeA, set,
		&armdns.RecordSetsClientCreateOrUpdateOptions{IfNoneMatch: to.Ptr("*")})

	return err
}

// networkWithSubnet creates the virtual network vnet with the subnet sn.
func networkWithSubnet(ctx context.Context, opts *arm.ClientOptions) error {
	vnets, err := armnetwork.NewVirtualNetworksClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	vnet, err := vnets.BeginCreateOrUpdate(ctx, fpRG, "vnet", armnetwork.VirtualNetwork{
		Location: to.Ptr(fpLoc),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name: to.Ptr("sn"), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
			}},
		},
	}, nil)

	return done(ctx, vnet, err)
}

func createPublicIP(ctx context.Context, opts *arm.ClientOptions) error {
	pips, err := armnetwork.NewPublicIPAddressesClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return err
	}

	pip, err := pips.BeginCreateOrUpdate(ctx, fpRG, "pip", armnetwork.PublicIPAddress{
		Location: to.Ptr(fpLoc),
		SKU:      &armnetwork.PublicIPAddressSKU{Name: to.Ptr(armnetwork.PublicIPAddressSKUNameStandard)},
		Properties: &armnetwork.PublicIPAddressPropertiesFormat{
			PublicIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodStatic),
		},
	}, nil)

	return done(ctx, pip, err)
}

// nicWithPublicIP creates a virtual network, a public IP and the interface nic1
// that holds both, and returns the interface.
func nicWithPublicIP(ctx context.Context, opts *arm.ClientOptions) (*armnetwork.InterfacesClient, armnetwork.Interface, error) {
	nic := armnetwork.Interface{
		Location: to.Ptr(fpLoc),
		Properties: &armnetwork.InterfacePropertiesFormat{IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
			Name: to.Ptr("ipconfig1"),
			Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{
				Subnet:          &armnetwork.Subnet{ID: to.Ptr(fpNetwork + "/virtualNetworks/vnet/subnets/sn")},
				PublicIPAddress: &armnetwork.PublicIPAddress{ID: to.Ptr(fpNetwork + "/publicIPAddresses/pip")},
			},
		}}},
	}

	if err := networkWithSubnet(ctx, opts); err != nil {
		return nil, nic, setup(err)
	}

	if err := createPublicIP(ctx, opts); err != nil {
		return nil, nic, setup(err)
	}

	nics, err := armnetwork.NewInterfacesClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return nil, nic, setup(err)
	}

	created, err := nics.BeginCreateOrUpdate(ctx, fpRG, "nic1", nic, nil)
	if err := done(ctx, created, err); err != nil {
		return nil, nic, setup(err)
	}

	return nics, nic, nil
}

func networkSubnetInUse(ctx context.Context, opts *arm.ClientOptions) error {
	if _, _, err := nicWithPublicIP(ctx, opts); err != nil {
		return err
	}

	subnets, err := armnetwork.NewSubnetsClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return setup(err)
	}

	poller, err := subnets.BeginDelete(ctx, fpRG, "vnet", "sn", nil)

	return done(ctx, poller, err)
}

func networkNATGatewayUsedPublicIP(ctx context.Context, opts *arm.ClientOptions) error {
	if _, _, err := nicWithPublicIP(ctx, opts); err != nil {
		return err
	}

	gateways, err := armnetwork.NewNatGatewaysClient(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return setup(err)
	}

	poller, err := gateways.BeginCreateOrUpdate(ctx, fpRG, "nat", armnetwork.NatGateway{
		Location: to.Ptr(fpLoc),
		SKU:      &armnetwork.NatGatewaySKU{Name: to.Ptr(armnetwork.NatGatewaySKUNameStandard)},
		Properties: &armnetwork.NatGatewayPropertiesFormat{
			PublicIPAddresses: []*armnetwork.SubResource{{ID: to.Ptr(fpNetwork + "/publicIPAddresses/pip")}},
		},
	}, nil)

	return done(ctx, poller, err)
}

// attachedDisk creates the disk data and the VM vm1 that holds it. The returned
// function creates another VM with the same disk.
func attachedDisk(ctx context.Context, opts *arm.ClientOptions) (*armcompute.DisksClient, func(name string) error, error) {
	nics, nic, err := nicWithPublicIP(ctx, opts)
	if err != nil {
		return nil, nil, err
	}

	nic.Properties.IPConfigurations[0].Properties.PublicIPAddress = nil

	nic2, err := nics.BeginCreateOrUpdate(ctx, fpRG, "nic2", nic, nil)
	if err := done(ctx, nic2, err); err != nil {
		return nil, nil, setup(err)
	}

	factory, err := armcompute.NewClientFactory(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return nil, nil, setup(err)
	}

	disks := factory.NewDisksClient()

	disk, err := disks.BeginCreateOrUpdate(ctx, fpRG, "data", armcompute.Disk{
		Location: to.Ptr(fpLoc),
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)},
			DiskSizeGB:   to.Ptr[int32](8),
		},
	}, nil)
	if err := done(ctx, disk, err); err != nil {
		return nil, nil, setup(err)
	}

	createVM := func(name, nicName string) error {
		poller, err := factory.NewVirtualMachinesClient().BeginCreateOrUpdate(ctx, fpRG, name, vmWithDataDisk(name, nicName), nil)

		return done(ctx, poller, err)
	}

	if err := createVM("vm1", "nic1"); err != nil {
		return nil, nil, setup(err)
	}

	return disks, func(name string) error { return createVM(name, "nic2") }, nil
}

func vmWithDataDisk(name, nic string) armcompute.VirtualMachine {
	diskID := "/subscriptions/" + fpSub + "/resourceGroups/" + fpRG + "/providers/Microsoft.Compute/disks/data"

	return armcompute.VirtualMachine{
		Location: to.Ptr(fpLoc),
		Properties: &armcompute.VirtualMachineProperties{
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
			OSProfile: &armcompute.OSProfile{
				ComputerName: to.Ptr(name), AdminUsername: to.Ptr("azureuser"), AdminPassword: to.Ptr("Cloudemu-1234"),
			},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{
				{ID: to.Ptr(fpNetwork + "/networkInterfaces/" + nic)},
			}},
			StorageProfile: &armcompute.StorageProfile{
				ImageReference: &armcompute.ImageReference{
					Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest"),
				},
				DataDisks: []*armcompute.DataDisk{{
					Lun: to.Ptr[int32](0), CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesAttach),
					ManagedDisk: &armcompute.ManagedDiskParameters{ID: to.Ptr(diskID)},
				}},
			},
		},
	}
}

func computeDeleteAttachedDisk(ctx context.Context, opts *arm.ClientOptions) error {
	disks, _, err := attachedDisk(ctx, opts)
	if err != nil {
		return err
	}

	poller, err := disks.BeginDelete(ctx, fpRG, "data", nil)

	return done(ctx, poller, err)
}

func computeAttachForeignDisk(ctx context.Context, opts *arm.ClientOptions) error {
	_, createVM, err := attachedDisk(ctx, opts)
	if err != nil {
		return err
	}

	return createVM("vm2")
}

func webPlanInUse(ctx context.Context, opts *arm.ClientOptions) error {
	factory, err := armappservice.NewClientFactory(fpSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		return setup(err)
	}

	plans := factory.NewPlansClient()

	plan, err := plans.BeginCreateOrUpdate(ctx, fpRG, "plan", armappservice.Plan{
		Location: to.Ptr(fpLoc), SKU: &armappservice.SKUDescription{Name: to.Ptr("B1"), Tier: to.Ptr("Basic")},
	}, nil)
	if err := done(ctx, plan, err); err != nil {
		return setup(err)
	}

	planID := "/subscriptions/" + fpSub + "/resourceGroups/" + fpRG + "/providers/Microsoft.Web/serverfarms/plan"

	app, err := factory.NewWebAppsClient().BeginCreateOrUpdate(ctx, fpRG, "fp-app", armappservice.Site{
		Kind: to.Ptr("app"), Location: to.Ptr(fpLoc),
		Properties: &armappservice.SiteProperties{ServerFarmID: to.Ptr(planID), SiteConfig: &armappservice.SiteConfig{}},
	}, nil)
	if err := done(ctx, app, err); err != nil {
		return setup(err)
	}

	_, err = plans.Delete(ctx, fpRG, "plan", nil)

	return err
}
