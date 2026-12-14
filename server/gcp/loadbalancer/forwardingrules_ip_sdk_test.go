package loadbalancer_test

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2/apierror"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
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
	cloudP := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		LB: cloudP.LB, Compute: cloudP.GCE, Networking: cloudP.VPC,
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
