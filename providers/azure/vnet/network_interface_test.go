package vnet

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func newNICMock(t *testing.T) *Mock {
	t.Helper()

	m := New(config.NewOptions())

	for id, cidr := range map[string]string{
		"subnet-1": "10.0.1.0/24", "subnet-2": "10.0.2.0/24", "subnet-9": "10.9.1.0/24",
		"subnet-tiny": "10.0.0.0/30", "subnet-small": "10.0.1.0/29",
	} {
		m.subnets.Set(id, &subnetData{ID: id, CIDRBlock: cidr})
	}

	return m
}

func dynamicConfig(subnetID string) driver.AzureNICConfig {
	return driver.AzureNICConfig{
		Location: "eastus",
		IPConfigs: []driver.AzureIPConfig{{
			Name:     "ipconfig1",
			SubnetID: subnetID,
			Primary:  true,
		}},
	}
}

func TestNICCreateAllocatesPrivateIP(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	nic, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if got := nic.IPConfigs[0].PrivateIP; got != "10.0.1.4" {
		t.Errorf("privateIP=%q want 10.0.1.4", got)
	}

	if nic.IPConfigs[0].AllocationMethod != "Dynamic" {
		t.Errorf("allocationMethod=%q want Dynamic (default)", nic.IPConfigs[0].AllocationMethod)
	}

	if nic.MACAddress == "" || nic.ResourceGUID == "" || nic.ETag == "" {
		t.Errorf("server-assigned fields empty: mac=%q guid=%q etag=%q", nic.MACAddress, nic.ResourceGUID, nic.ETag)
	}
}

func TestNICAllocationIsSequentialAndCollisionFree(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	a, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	b, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-b", dynamicConfig("subnet-1"))

	if a.IPConfigs[0].PrivateIP != "10.0.1.4" || b.IPConfigs[0].PrivateIP != "10.0.1.5" {
		t.Errorf("IPs = %q, %q; want 10.0.1.4, 10.0.1.5", a.IPConfigs[0].PrivateIP, b.IPConfigs[0].PrivateIP)
	}

	// A NIC in a different subnet starts its own range.
	c, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-c", dynamicConfig("subnet-2"))
	if c.IPConfigs[0].PrivateIP != "10.0.2.4" {
		t.Errorf("subnet-2 IP=%q want 10.0.2.4", c.IPConfigs[0].PrivateIP)
	}
}

func TestNICIdempotentUpdateKeepsIdentityAndIP(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	first, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	second, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	if err != nil {
		t.Fatalf("re-put: %v", err)
	}

	list, _ := m.ListNetworkInterfaces(ctx, "rg-1")
	if len(list) != 1 {
		t.Fatalf("list=%d want 1 (idempotent PUT must not duplicate)", len(list))
	}

	if second.ResourceGUID != first.ResourceGUID {
		t.Errorf("resourceGuid changed on update: %q -> %q", first.ResourceGUID, second.ResourceGUID)
	}

	if second.IPConfigs[0].PrivateIP != "10.0.1.4" {
		t.Errorf("re-PUT reallocated a different IP %q, want stable 10.0.1.4", second.IPConfigs[0].PrivateIP)
	}
}

func TestNICStaticAllocation(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	cfg := driver.AzureNICConfig{
		Location: "eastus",
		IPConfigs: []driver.AzureIPConfig{{
			Name:             "ipconfig1",
			SubnetID:         "subnet-1",
			AllocationMethod: "Static",
			PrivateIP:        "10.0.1.50",
		}},
	}

	nic, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-static", cfg)
	if err != nil {
		t.Fatalf("create static: %v", err)
	}

	if nic.IPConfigs[0].PrivateIP != "10.0.1.50" {
		t.Errorf("static IP=%q want 10.0.1.50 (submitted value must be kept)", nic.IPConfigs[0].PrivateIP)
	}
}

func TestNICStaticRequiresAddress(t *testing.T) {
	m := newNICMock(t)

	cfg := driver.AzureNICConfig{
		IPConfigs: []driver.AzureIPConfig{{Name: "ipconfig1", AllocationMethod: "Static"}},
	}

	_, err := m.CreateOrUpdateNetworkInterface(context.Background(), "rg-1", "nic-bad", cfg)
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("err=%v want InvalidArgument for Static without privateIPAddress", err)
	}
}

func TestNICResourceGroupScoping(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	_, _ = m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	_, _ = m.CreateOrUpdateNetworkInterface(ctx, "rg-2", "nic-b", dynamicConfig("subnet-9"))

	rg1, _ := m.ListNetworkInterfaces(ctx, "rg-1")
	if len(rg1) != 1 || rg1[0].Name != "nic-a" {
		t.Errorf("ListNetworkInterfaces(rg-1)=%v want just nic-a", rg1)
	}

	// A NIC in rg-1 must not be resolvable from rg-2.
	if _, err := m.GetNetworkInterface(ctx, "rg-2", "nic-a"); !cerrors.IsNotFound(err) {
		t.Errorf("cross-RG Get err=%v want NotFound", err)
	}

	all, _ := m.ListNetworkInterfaces(ctx, "")
	if len(all) != 2 {
		t.Errorf("subscription-wide list=%d want 2", len(all))
	}
}

func TestNICDistinctMACAndGUID(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	a, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))
	b, _ := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-b", dynamicConfig("subnet-1"))

	if a.MACAddress == b.MACAddress {
		t.Errorf("both NICs got the same MAC %q; each NIC must get a distinct address", a.MACAddress)
	}

	if a.ResourceGUID == b.ResourceGUID {
		t.Errorf("both NICs got the same resourceGuid %q; must be distinct", a.ResourceGUID)
	}
}

// AZ-052: Azure returns macAddress entirely in upper case, for example
// 00-0D-3A-55-6B-DF. Lower-case hex digits leaked out of the %08x format.
func TestNICMACAddressIsUpperCase(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	for _, name := range []string{"nic-a", "nic-b", "nic-c", "nic-d"} {
		nic, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", name, dynamicConfig("subnet-1"))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}

		if nic.MACAddress != strings.ToUpper(nic.MACAddress) {
			t.Errorf("%s: macAddress %q has lower-case letters; Azure returns it in upper case", name, nic.MACAddress)
		}

		if !nicMACPattern.MatchString(nic.MACAddress) {
			t.Errorf("%s: macAddress %q is not six upper-case hex octets separated by dashes", name, nic.MACAddress)
		}
	}
}

var nicMACPattern = regexp.MustCompile(`^00-0D-3A(-[0-9A-F]{2}){3}$`)

func TestNICSubnetExhaustedIsResourceExhausted(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	// A /30 has hosts .0-.3, all reserved by Azure, so the first assignable
	// host (.4) is already outside the block: allocation must report exhaustion
	// (which the wire layer maps to HTTP 400, not 500).
	_, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-tight", dynamicConfig("subnet-tiny"))
	if cerrors.GetCode(err) != cerrors.ResourceExhausted {
		t.Errorf("err=%v want ResourceExhausted for a /30 with no assignable host", err)
	}
}

func TestNICDeleteAttachedIsRejected(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	_, _ = m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", dynamicConfig("subnet-1"))

	// Simulate attachment to a VM.
	nic, _ := m.nics.Get(nicKey(m.opts.AccountID, "rg-1", "nic-a"))
	nic.VirtualMachineID = "/subscriptions/s/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm-a"

	if err := m.DeleteNetworkInterface(ctx, "rg-1", "nic-a"); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("delete attached err=%v want FailedPrecondition", err)
	}
}

func staticConfig(subnetID, ip string) driver.AzureNICConfig {
	cfg := dynamicConfig(subnetID)
	cfg.IPConfigs[0].AllocationMethod = "Static"
	cfg.IPConfigs[0].PrivateIP = ip

	return cfg
}

func TestNICStaticAddressMustBeUsable(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	m.subnets.Set("subnet-two", &subnetData{
		ID: "subnet-two", CIDRBlock: "10.0.3.0/24",
		Tags: map[string]string{"cloudemu:azureSubnetPrefixes": "10.0.3.0/24,10.0.4.0/24"},
	})
	m.subnets.Set("subnet-dual", &subnetData{
		ID: "subnet-dual", CIDRBlock: "10.0.5.0/24",
		Tags: map[string]string{"cloudemu:azureSubnetPrefixes": "10.0.5.0/24,fd00::/64"},
	})

	tests := []struct {
		name, subnet, ip string
		ok               bool
	}{
		{"outside the subnet", "subnet-2", "10.0.9.9", false},
		{"network address", "subnet-2", "10.0.2.0", false},
		{"first reserved host", "subnet-2", "10.0.2.1", false},
		{"last reserved host", "subnet-2", "10.0.2.3", false},
		{"broadcast address", "subnet-2", "10.0.2.255", false},
		{"not an address", "subnet-2", "10.0.2", false},
		{"first usable", "subnet-2", "10.0.2.4", true},
		{"last usable", "subnet-2", "10.0.2.254", true},
		{"IPv6 of a dual-stack subnet", "subnet-dual", "fd00::10", true},
		{"IPv4 of a dual-stack subnet", "subnet-dual", "10.0.5.10", true},
		{"reserved, in IPv6 form", "subnet-2", "::ffff:10.0.2.1", false},
		{"second range of the subnet", "subnet-two", "10.0.4.10", true},
		{"reserved in the second range", "subnet-two", "10.0.4.1", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", tt.name, staticConfig(tt.subnet, tt.ip))
			if tt.ok {
				if err != nil {
					t.Fatalf("%s in %s: %v", tt.ip, tt.subnet, err)
				}

				return
			}

			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("%s in %s: err=%v want InvalidArgument", tt.ip, tt.subnet, err)
			}

			if _, gerr := m.GetNetworkInterface(ctx, "rg-1", tt.name); !cerrors.IsNotFound(gerr) {
				t.Errorf("NIC stored although rejected: %v", gerr)
			}
		})
	}
}

func TestNICStaticAddressInUse(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	cfg := driver.AzureNICConfig{
		Location: "eastus",
		IPConfigs: []driver.AzureIPConfig{{
			Name: "ipconfig1", SubnetID: "subnet-1",
			AllocationMethod: "Static", PrivateIP: "10.0.1.50",
		}},
	}

	if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", cfg); err != nil {
		t.Fatalf("create nic-a: %v", err)
	}

	// Re-PUT of the same NIC keeps its own address.
	if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-a", cfg); err != nil {
		t.Fatalf("re-PUT nic-a: %v", err)
	}

	if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-b", cfg); !cerrors.IsInvalidArgument(err) {
		t.Errorf("err=%v want InvalidArgument for a static IP another NIC holds", err)
	}
}

func TestNICUpdateKeepsDynamicIP(t *testing.T) {
	m := newNICMock(t)
	ctx := context.Background()

	const subnet = "subnet-small"

	// The NIC holds the broadcast address, as one restored from a snapshot
	// taken before the broadcast address was reserved could. It gets the
	// address while the subnet is still larger.
	m.subnets.Set(subnet, &subnetData{ID: subnet, CIDRBlock: "10.0.1.0/28"})

	if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-old", staticConfig(subnet, "10.0.1.7")); err != nil {
		t.Fatalf("create: %v", err)
	}

	m.subnets.Set(subnet, &subnetData{ID: subnet, CIDRBlock: "10.0.1.0/29"})

	for _, n := range []string{"nic-a", "nic-b", "nic-c"} {
		if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", n, dynamicConfig(subnet)); err != nil {
			t.Fatalf("fill %s: %v", n, err)
		}
	}

	// The subnet is now full; re-putting a dynamic config keeps the held IP.
	nic, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-old", dynamicConfig(subnet))
	if err != nil {
		t.Fatalf("re-put in a full subnet: %v", err)
	}

	if got := nic.IPConfigs[0].PrivateIP; got != "10.0.1.7" {
		t.Errorf("privateIP=%q want 10.0.1.7 kept", got)
	}

	b, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-b", dynamicConfig(subnet))
	if err != nil || b.IPConfigs[0].PrivateIP != "10.0.1.5" {
		t.Errorf("re-put nic-b = %+v, %v; want 10.0.1.5 kept", b, err)
	}

	if _, err := m.CreateOrUpdateNetworkInterface(ctx, "rg-1", "nic-new", dynamicConfig(subnet)); cerrors.GetCode(err) != cerrors.ResourceExhausted {
		t.Errorf("new NIC in a full subnet: err=%v, want ResourceExhausted", err)
	}
}
