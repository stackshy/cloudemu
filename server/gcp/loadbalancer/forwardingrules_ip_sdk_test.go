package loadbalancer_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2/apierror"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const ipRegion = "us-central1"

type ipEnv struct {
	ts      *httptest.Server
	frc     *gcpcompute.ForwardingRulesClient
	addrs   *gcpcompute.AddressesClient
	insts   *gcpcompute.InstancesClient
	subnets string
}

func newIPEnv(t *testing.T) *ipEnv {
	t.Helper()

	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p", testProject, "p-a", "p-b", "producer-proj"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		LB: cloudP.LB, Compute: cloudP.GCE, Networking: cloudP.VPC,
		Operations: cloudP.Operations,
	}))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client())}

	nets, err := gcpcompute.NewNetworksRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	subs, err := gcpcompute.NewSubnetworksRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	addrs, err := gcpcompute.NewAddressesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	insts, err := gcpcompute.NewInstancesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = nets.Close(); _ = subs.Close(); _ = addrs.Close(); _ = insts.Close() })

	must := func(op *gcpcompute.Operation, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		if err := op.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}

	must(nets.Insert(ctx, &computepb.InsertNetworkRequest{Project: testProject, NetworkResource: &computepb.Network{
		Name: ptrStr("ipnet"), AutoCreateSubnetworks: ptrBool(false),
	}}))
	must(subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: ipRegion, SubnetworkResource: &computepb.Subnetwork{
		Name: ptrStr("ipsub"), IpCidrRange: ptrStr("10.20.0.0/24"),
		Network: ptrStr("projects/" + testProject + "/global/networks/ipnet"),
	}}))

	return &ipEnv{
		ts: ts, addrs: addrs, insts: insts,
		frc:     newRegionalForwardingRulesClient(t, ts.URL, option.WithHTTPClient(ts.Client())),
		subnets: "projects/" + testProject + "/regions/" + ipRegion + "/subnetworks/ipsub",
	}
}

func (e *ipEnv) insert(name, ip string) error {
	ctx := context.Background()
	fr := &computepb.ForwardingRule{
		Name: ptrStr(name), LoadBalancingScheme: ptrStr("INTERNAL"), IPProtocol: ptrStr("TCP"), Ports: []string{"80"},
		Network:    ptrStr("projects/" + testProject + "/global/networks/ipnet"),
		Subnetwork: ptrStr(e.subnets),
	}

	if ip != "" {
		fr.IPAddress = ptrStr(ip)
	}

	return callOp(ctx, func() (*gcpcompute.Operation, error) {
		return e.frc.Insert(ctx, &computepb.InsertForwardingRuleRequest{Project: testProject, Region: ipRegion, ForwardingRuleResource: fr})
	})
}

func (e *ipEnv) ruleIP(t *testing.T, name string) string {
	t.Helper()

	got, err := e.frc.Get(context.Background(), &computepb.GetForwardingRuleRequest{
		Project: testProject, Region: ipRegion, ForwardingRule: name,
	})
	if err != nil {
		t.Fatal(err)
	}

	return got.GetIPAddress()
}

func wantHTTP(t *testing.T, what string, err error, code int) {
	t.Helper()

	var ae *apierror.APIError
	if err == nil || !errors.As(err, &ae) || ae.HTTPCode() != code {
		t.Fatalf("%s: err=%v, want HTTP %d", what, err, code)
	}
}

func TestSDKGCPInternalForwardingRuleGetsSubnetIP(t *testing.T) {
	e := newIPEnv(t)

	if err := e.insert("fr1", ""); err != nil {
		t.Fatal(err)
	}

	_, cidr, _ := net.ParseCIDR("10.20.0.0/24")
	ip := e.ruleIP(t, "fr1")

	if !cidr.Contains(net.ParseIP(ip)) {
		t.Fatalf("ephemeral IP %q is not in 10.20.0.0/24", ip)
	}

	if err := e.insert("fr2", ""); err != nil {
		t.Fatal(err)
	}

	if ip2 := e.ruleIP(t, "fr2"); ip2 == ip {
		t.Fatalf("two rules share IP %s", ip)
	}
}

func TestSDKGCPInternalForwardingRuleExplicitIP(t *testing.T) {
	e := newIPEnv(t)

	if err := e.insert("fr1", "10.20.0.50"); err != nil {
		t.Fatal(err)
	}

	if got := e.ruleIP(t, "fr1"); got != "10.20.0.50" {
		t.Fatalf("IP = %q", got)
	}

	wantHTTP(t, "duplicate IP", e.insert("fr2", "10.20.0.50"), 400)
	wantHTTP(t, "outside range", e.insert("fr3", "192.168.1.5"), 400)
	wantHTTP(t, "not an IP", e.insert("fr4", "10.20.0.999"), 400)
	wantHTTP(t, "missing address ref", e.insert("fr5", "regions/"+ipRegion+"/addresses/nope"), 404)
}

func TestSDKGCPInternalForwardingRuleSharesSubnetWithAddressesAndInstances(t *testing.T) {
	e := newIPEnv(t)
	ctx := context.Background()

	if err := e.insert("fr1", ""); err != nil {
		t.Fatal(err)
	}

	ruleIP := e.ruleIP(t, "fr1")

	if err := callOp(ctx, func() (*gcpcompute.Operation, error) {
		return e.addrs.Insert(ctx, &computepb.InsertAddressRequest{Project: testProject, Region: ipRegion,
			AddressResource: &computepb.Address{Name: ptrStr("a1"), AddressType: ptrStr("INTERNAL"), Subnetwork: ptrStr(e.subnets)}})
	}); err != nil {
		t.Fatal(err)
	}

	addr, err := e.addrs.Get(ctx, &computepb.GetAddressRequest{Project: testProject, Region: ipRegion, Address: "a1"})
	if err != nil {
		t.Fatal(err)
	}

	if addr.GetAddress() == ruleIP {
		t.Fatalf("reserved address took the rule's IP %s", ruleIP)
	}

	zone := ipRegion + "-a"
	if err := callOp(ctx, func() (*gcpcompute.Operation, error) {
		return e.insts.Insert(ctx, &computepb.InsertInstanceRequest{Project: testProject, Zone: zone,
			InstanceResource: &computepb.Instance{
				Name: ptrStr("vm1"), MachineType: ptrStr("zones/" + zone + "/machineTypes/e2-small"),
				NetworkInterfaces: []*computepb.NetworkInterface{{Subnetwork: ptrStr(e.subnets)}},
			}})
	}); err != nil {
		t.Fatal(err)
	}

	vm, err := e.insts.Get(ctx, &computepb.GetInstanceRequest{Project: testProject, Zone: zone, Instance: "vm1"})
	if err != nil {
		t.Fatal(err)
	}

	if vmIP := vm.GetNetworkInterfaces()[0].GetNetworkIP(); vmIP == ruleIP || vmIP == addr.GetAddress() {
		t.Fatalf("instance IP %s collides with rule %s / address %s", vmIP, ruleIP, addr.GetAddress())
	}

	// A rule created after the instance avoids its IP too.
	if err := e.insert("fr2", vm.GetNetworkInterfaces()[0].GetNetworkIP()); err == nil {
		t.Fatal("rule accepted an IP held by an instance")
	}

	if !strings.HasPrefix(ruleIP, "10.20.0.") {
		t.Fatalf("rule IP %s outside subnet", ruleIP)
	}
}

// TestSDKGCPForwardingRuleAddressReferences gives a rule its reserved address
// in every form the API takes. gcloud --address NAME and Terraform's
// self_link both send a full URL.
func TestSDKGCPForwardingRuleAddressReferences(t *testing.T) {
	e := newIPEnv(t)
	ctx := context.Background()

	regional := "projects/" + testProject + "/regions/" + ipRegion + "/addresses/"

	for i, prefix := range []string{
		"https://www.googleapis.com/compute/v1/" + regional,
		e.ts.URL + "/compute/v1/" + regional,
		"https://compute.googleapis.com/compute/beta/" + regional,
		regional,
		"regions/" + ipRegion + "/addresses/",
	} {
		name := fmt.Sprintf("vip%d", i)
		ip := fmt.Sprintf("10.20.0.%d", 100+i)

		if err := e.reserve(name, ip, ""); err != nil {
			t.Fatal(err)
		}

		if err := e.insert("fr-"+name, prefix+name); err != nil {
			t.Errorf("IPAddress %s: %v", prefix+name, err)
			continue
		}

		if got := e.ruleIP(t, "fr-"+name); got != ip {
			t.Errorf("IPAddress %s: rule IP %s, want %s", prefix+name, got, ip)
		}
	}

	wantHTTP(t, "URL of no address", e.insert("bad1", "https://www.googleapis.com/compute/v1/"+regional+"nope"), 404)
	wantHTTP(t, "URL of another resource", e.insert("bad2", "https://www.googleapis.com/compute/v1/projects/p/global/networks/n"), 400)
	wantHTTP(t, "not an address", e.insert("bad3", "10.20.0.0:80"), 400)

	opts := []option.ClientOption{option.WithEndpoint(e.ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(e.ts.Client())}

	global, err := gcpcompute.NewGlobalAddressesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer global.Close()

	rules, err := gcpcompute.NewGlobalForwardingRulesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer rules.Close()

	if err := callOp(ctx, func() (*gcpcompute.Operation, error) {
		return global.Insert(ctx, &computepb.InsertGlobalAddressRequest{
			Project: testProject, AddressResource: &computepb.Address{Name: ptrStr("glob"), Address: ptrStr("34.1.2.3")},
		})
	}); err != nil {
		t.Fatal(err)
	}

	if err := callOp(ctx, func() (*gcpcompute.Operation, error) {
		return rules.Insert(ctx, &computepb.InsertGlobalForwardingRuleRequest{
			Project: testProject, ForwardingRuleResource: &computepb.ForwardingRule{
				Name: ptrStr("fr-glob"), LoadBalancingScheme: ptrStr("EXTERNAL"), PortRange: ptrStr("80"), IPProtocol: ptrStr("TCP"),
				IPAddress: ptrStr("https://www.googleapis.com/compute/v1/projects/" + testProject + "/global/addresses/glob"),
			},
		})
	}); err != nil {
		t.Fatalf("global rule with the URL of a global address: %v", err)
	}

	got, err := rules.Get(ctx, &computepb.GetGlobalForwardingRuleRequest{Project: testProject, ForwardingRule: "fr-glob"})
	if err != nil || got.GetIPAddress() != "34.1.2.3" {
		t.Fatalf("global rule IP %s err %v, want 34.1.2.3", got.GetIPAddress(), err)
	}
}

// reserve inserts an internal address with ip and purpose in the subnetwork.
func (e *ipEnv) reserve(name, ip, purpose string) error {
	ctx := context.Background()
	addr := &computepb.Address{Name: ptrStr(name), AddressType: ptrStr("INTERNAL"), Subnetwork: ptrStr(e.subnets), Address: ptrStr(ip)}

	if purpose != "" {
		addr.Purpose = ptrStr(purpose)
	}

	return callOp(ctx, func() (*gcpcompute.Operation, error) {
		return e.addrs.Insert(ctx, &computepb.InsertAddressRequest{Project: testProject, Region: ipRegion, AddressResource: addr})
	})
}

// TestSDKGCPSharedLoadBalancerVIP serves ports 80 and 443 of one internal IP
// from two rules, which an address of purpose SHARED_LOADBALANCER_VIP allows.
// The address lists both rules and cannot be deleted until both are gone.
func TestSDKGCPSharedLoadBalancerVIP(t *testing.T) {
	e := newIPEnv(t)
	ctx := context.Background()

	if err := e.reserve("vip", "10.20.0.50", "SHARED_LOADBALANCER_VIP"); err != nil {
		t.Fatal(err)
	}

	rule := func(name, port string) error {
		return callOp(ctx, func() (*gcpcompute.Operation, error) {
			return e.frc.Insert(ctx, &computepb.InsertForwardingRuleRequest{Project: testProject, Region: ipRegion,
				ForwardingRuleResource: &computepb.ForwardingRule{
					Name: ptrStr(name), LoadBalancingScheme: ptrStr("INTERNAL"), IPProtocol: ptrStr("TCP"), Ports: []string{port},
					Network: ptrStr("projects/" + testProject + "/global/networks/ipnet"), Subnetwork: ptrStr(e.subnets),
					IPAddress: ptrStr("10.20.0.50"),
				}})
		})
	}
	address := func() *computepb.Address {
		t.Helper()

		a, err := e.addrs.Get(ctx, &computepb.GetAddressRequest{Project: testProject, Region: ipRegion, Address: "vip"})
		if err != nil {
			t.Fatal(err)
		}

		return a
	}
	deleteAddress := func() error {
		return callOp(ctx, func() (*gcpcompute.Operation, error) {
			return e.addrs.Delete(ctx, &computepb.DeleteAddressRequest{Project: testProject, Region: ipRegion, Address: "vip"})
		})
	}

	for name, port := range map[string]string{"fr80": "80", "fr443": "443"} {
		if err := rule(name, port); err != nil {
			t.Fatalf("%s on the shared address: %v", name, err)
		}
	}

	wantHTTP(t, "a second rule on port 443", rule("fr443b", "443"), 400)

	if a := address(); a.GetStatus() != "IN_USE" || len(a.GetUsers()) != 2 {
		t.Fatalf("shared address: status %s users %v, want IN_USE by two rules", a.GetStatus(), a.GetUsers())
	}

	for _, name := range []string{"fr80", "fr443"} {
		wantHTTP(t, "delete the address before "+name, deleteAddress(), 400)

		if err := callOp(ctx, func() (*gcpcompute.Operation, error) {
			return e.frc.Delete(ctx, &computepb.DeleteForwardingRuleRequest{Project: testProject, Region: ipRegion, ForwardingRule: name})
		}); err != nil {
			t.Fatal(err)
		}
	}

	if a := address(); a.GetStatus() != "RESERVED" || len(a.GetUsers()) != 0 {
		t.Fatalf("after both rules: status %s users %v, want RESERVED, none", a.GetStatus(), a.GetUsers())
	}

	if err := deleteAddress(); err != nil {
		t.Fatal(err)
	}
}
