package vpc_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// leaseEnv is a GCP server with networking, compute and load balancing, and
// one network with one subnetwork, for the subnet lease tests.
type leaseEnv struct {
	subs   *gcpcompute.SubnetworksClient
	insts  *gcpcompute.InstancesClient
	addrs  *gcpcompute.AddressesClient
	rules  *gcpcompute.ForwardingRulesClient
	subnet string // relative path of the subnetwork
}

const (
	leaseNet    = "lease-net"
	leaseSubnet = "lease-sub"
)

func newLeaseEnv(t *testing.T) *leaseEnv {
	t.Helper()

	ctx := context.Background()
	p := cloudemu.NewGCP()

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: p.VPC, Compute: p.GCE, LB: p.LB}))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client())}

	addrs, err := gcpcompute.NewAddressesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	rules, err := gcpcompute.NewForwardingRulesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = addrs.Close(); _ = rules.Close() })

	e := &leaseEnv{
		subs: newSubnetsClient(t, ts), insts: newInstancesClient(t, ts), addrs: addrs, rules: rules,
		subnet: "projects/" + testProject + "/regions/" + testRegion + "/subnetworks/" + leaseSubnet,
	}

	insertNetworkNamed(t, ctx, newNetworksClient(t, ts), leaseNet)
	insertSubnet2(t, ctx, e.subs, testRegion, leaseSubnet, leaseNet, "10.30.0.0/24")

	return e
}

// opDone returns a func that waits for the operation of a call to finish.
func opDone(ctx context.Context) func(*gcpcompute.Operation, error) error {
	return func(op *gcpcompute.Operation, err error) error {
		if err != nil {
			return err
		}

		return op.Wait(ctx)
	}
}

func (e *leaseEnv) instance(ctx context.Context, name, ip string) error {
	nic := &computepb.NetworkInterface{Subnetwork: ptrStr(e.subnet)}
	if ip != "" {
		nic.NetworkIP = ptrStr(ip)
	}

	return opDone(ctx)(e.insts.Insert(ctx, &computepb.InsertInstanceRequest{
		Project: testProject, Zone: zoneInRegion,
		InstanceResource: &computepb.Instance{
			Name: ptrStr(name), MachineType: ptrStr("zones/" + zoneInRegion + "/machineTypes/e2-micro"),
			NetworkInterfaces: []*computepb.NetworkInterface{nic},
		},
	}))
}

func (e *leaseEnv) deleteInstance(ctx context.Context, name string) error {
	return opDone(ctx)(e.insts.Delete(ctx, &computepb.DeleteInstanceRequest{Project: testProject, Zone: zoneInRegion, Instance: name}))
}

func (e *leaseEnv) internalAddress(ctx context.Context, name string) error {
	return opDone(ctx)(e.addrs.Insert(ctx, &computepb.InsertAddressRequest{
		Project: testProject, Region: testRegion,
		AddressResource: &computepb.Address{Name: ptrStr(name), AddressType: ptrStr("INTERNAL"), Subnetwork: ptrStr(e.subnet)},
	}))
}

func (e *leaseEnv) address(ctx context.Context, name string) (*computepb.Address, error) {
	return e.addrs.Get(ctx, &computepb.GetAddressRequest{Project: testProject, Region: testRegion, Address: name})
}

func (e *leaseEnv) internalRule(ctx context.Context, name string) error {
	return opDone(ctx)(e.rules.Insert(ctx, &computepb.InsertForwardingRuleRequest{
		Project: testProject, Region: testRegion,
		ForwardingRuleResource: &computepb.ForwardingRule{
			Name: ptrStr(name), LoadBalancingScheme: ptrStr("INTERNAL"), IPProtocol: ptrStr("TCP"), Ports: []string{"80"},
			Network:    ptrStr("projects/" + testProject + "/global/networks/" + leaseNet),
			Subnetwork: ptrStr(e.subnet),
		},
	}))
}

// TestReservedAddressBecomesInUseWithInstance reserves an internal address and
// starts an instance on its IP: the address reads IN_USE with the instance in
// users, and after the instance is deleted it is RESERVED with no users.
func TestReservedAddressBecomesInUseWithInstance(t *testing.T) {
	ctx := context.Background()
	e := newLeaseEnv(t)

	if err := e.internalAddress(ctx, "db-ip"); err != nil {
		t.Fatal(err)
	}

	addr, err := e.address(ctx, "db-ip")
	if err != nil {
		t.Fatal(err)
	}

	if err := e.instance(ctx, "db-vm", addr.GetAddress()); err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"A11"}, Symptom: "status RESERVED, want IN_USE"}

	servetest.Expect(t, gap, "address-users", func() error {
		return addressUsage(ctx, e, "IN_USE", "/zones/"+zoneInRegion+"/instances/db-vm")
	})

	if err := e.deleteInstance(ctx, "db-vm"); err != nil {
		t.Fatal(err)
	}

	if err := addressUsage(ctx, e, "RESERVED", ""); err != nil {
		t.Fatal(err)
	}
}

// addressUsage checks the status of address db-ip and that its users are the
// one user ending in user, or none when user is empty.
func addressUsage(ctx context.Context, e *leaseEnv, status, user string) error {
	got, err := e.address(ctx, "db-ip")
	if err != nil {
		return err
	}

	if got.GetStatus() != status {
		return fmt.Errorf("status %s, want %s", got.GetStatus(), status)
	}

	switch {
	case user == "" && len(got.GetUsers()) != 0:
		return fmt.Errorf("users %v, want none", got.GetUsers())
	case user != "" && (len(got.GetUsers()) != 1 || !slices.ContainsFunc(got.GetUsers(), func(u string) bool {
		return strings.HasSuffix(u, user)
	})):
		return fmt.Errorf("users %v, want one ending in %s", got.GetUsers(), user)
	}

	return nil
}
