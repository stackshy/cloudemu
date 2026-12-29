package vpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	gcplb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const leaseRegion = "us-central1"

func leaseOpts() *config.Options {
	return config.NewOptions(config.WithRegion(leaseRegion), config.WithProjectID("p1"))
}

// newLeaseSubnet returns a VPC mock with one subnetwork of cidr.
func newLeaseSubnet(t *testing.T, opts *config.Options, cidr string) (*vpc.Mock, string) {
	t.Helper()

	m := vpc.New(opts)
	ctx := context.Background()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}

	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: v.ID, CIDRBlock: cidr, AvailabilityZone: leaseRegion})
	if err != nil {
		t.Fatal(err)
	}

	return m, s.ID
}

func wantCode(t *testing.T, what string, err error, code cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != code {
		t.Fatalf("%s: err %v, want %s", what, err, code)
	}
}

// wantReason checks a failed precondition and its documented reason.
func wantReason(t *testing.T, what string, err error, reason string) {
	t.Helper()
	wantCode(t, what, err, cerrors.FailedPrecondition)

	if got := cerrors.ReasonOf(err); got != reason {
		t.Errorf("%s: reason %q, want %s", what, got, reason)
	}
}

func insertInternalAddress(ctx context.Context, m *vpc.Mock, name, subnet, ip string) error {
	body, _ := json.Marshal(map[string]string{"name": name, "addressType": "INTERNAL", "subnetwork": subnet, "address": ip})

	return m.InsertGCPAddress(ctx, driver.GCPAddress{Project: "p1", Scope: leaseRegion, Name: name, Body: body})
}

// addressState returns the status, users and IP of a reserved address.
func addressState(t *testing.T, m *vpc.Mock, name string) (status string, users []string, ip string) {
	t.Helper()

	a, err := m.GetGCPAddress(context.Background(), "p1", leaseRegion, name)
	if err != nil {
		t.Fatal(err)
	}

	var body struct {
		Status  string   `json:"status"`
		Users   []string `json:"users"`
		Address string   `json:"address"`
	}

	if err := json.Unmarshal(a.Body, &body); err != nil {
		t.Fatal(err)
	}

	return body.Status, body.Users, body.Address
}

// TestReserveFirstFree hands out a /29's host addresses from .2 (GCP keeps the
// network, gateway, second-to-last and broadcast addresses), then reports the
// range exhausted.
func TestReserveFirstFree(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/29")

	for i, want := range []string{"10.1.0.2", "10.1.0.3", "10.1.0.4", "10.1.0.5"} {
		got, err := m.ReserveSubnetIP(ctx, subnet, "", fmt.Sprintf("holder-%d", i))
		if err != nil {
			t.Fatal(err)
		}

		if got != want {
			t.Fatalf("reservation %d: ip %s, want %s", i, got, want)
		}
	}

	_, err := m.ReserveSubnetIP(ctx, subnet, "", "holder-4")
	wantCode(t, "exhausted range", err, cerrors.ResourceExhausted)

	if r, msg := cerrors.ReasonOf(err), cerrors.Message(err); r != "IP_SPACE_EXHAUSTED" || msg != "IP space of '"+subnet+"' is exhausted." {
		t.Fatalf("exhausted range: reason %q message %q", r, msg)
	}
}

// TestReserveWantedTaken checks a named IP: free is leased, held by another
// holder or outside the range is refused, the same holder again is a no-op,
// and an unknown subnetwork is NotFound.
func TestReserveWantedTaken(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	if got, err := m.ReserveSubnetIP(ctx, subnet, "10.1.0.30", "a"); err != nil || got != "10.1.0.30" {
		t.Fatalf("reserve wanted: ip %s err %v", got, err)
	}

	_, err := m.ReserveSubnetIP(ctx, subnet, "10.1.0.30", "b")
	wantCode(t, "IP held by another", err, cerrors.InvalidArgument)

	if got, err := m.ReserveSubnetIP(ctx, subnet, "10.1.0.30", "a"); err != nil || got != "10.1.0.30" {
		t.Fatalf("same holder again: ip %s err %v", got, err)
	}

	_, err = m.ReserveSubnetIP(ctx, subnet, "10.1.0.1", "b")
	wantCode(t, "gateway address", err, cerrors.InvalidArgument)

	_, err = m.ReserveSubnetIP(ctx, subnet, "10.9.0.5", "b")
	wantCode(t, "outside the range", err, cerrors.InvalidArgument)

	_, err = m.ReserveSubnetIP(ctx, "projects/p1/regions/us-central1/subnetworks/nope", "", "b")
	wantCode(t, "missing subnetwork", err, cerrors.NotFound)

	if got, err := m.ReserveSubnetIP(ctx, subnet, "", "b"); err != nil || got != "10.1.0.2" {
		t.Fatalf("first free beside a held IP: ip %s err %v", got, err)
	}
}

// TestReleaseReturnsReserved uses an internal address's IP for an instance:
// the address reads IN_USE with the instance in users and cannot be deleted;
// releasing the instance's lease returns it to RESERVED with no users.
func TestReleaseReturnsReserved(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	if err := insertInternalAddress(ctx, m, "db-ip", subnet, ""); err != nil {
		t.Fatal(err)
	}

	status, users, ip := addressState(t, m, "db-ip")
	if status != "RESERVED" || len(users) != 0 || ip != "10.1.0.2" {
		t.Fatalf("new address: status %s users %v ip %s, want RESERVED, none, 10.1.0.2", status, users, ip)
	}

	const vm = "projects/p1/zones/us-central1-a/instances/db-vm"

	if got, err := m.ReserveSubnetIP(ctx, subnet, ip, vm); err != nil || got != ip {
		t.Fatalf("use the address IP: ip %s err %v", got, err)
	}

	if status, users, _ = addressState(t, m, "db-ip"); status != "IN_USE" || len(users) != 1 || users[0] != vm {
		t.Fatalf("used address: status %s users %v, want IN_USE [%s]", status, users, vm)
	}

	_, err := m.ReserveSubnetIP(ctx, subnet, ip, "projects/p1/zones/us-central1-a/instances/other")
	wantCode(t, "second user", err, cerrors.InvalidArgument)

	err = m.DeleteGCPAddress(ctx, "p1", leaseRegion, "db-ip")
	wantReason(t, "delete an address in use", err, driver.GCPReasonResourceInUse)

	m.ReleaseSubnetIP(ctx, subnet, ip, vm)

	if status, users, _ = addressState(t, m, "db-ip"); status != "RESERVED" || len(users) != 0 {
		t.Fatalf("released address: status %s users %v, want RESERVED, none", status, users)
	}

	if err := m.DeleteGCPAddress(ctx, "p1", leaseRegion, "db-ip"); err != nil {
		t.Fatal(err)
	}

	if got, err := m.ReserveSubnetIP(ctx, subnet, ip, "x"); err != nil || got != ip {
		t.Fatalf("IP of a deleted address: ip %s err %v, want it free", got, err)
	}
}

// TestPromoteEphemeralIP reserves the IP a VM already uses: the address is
// IN_USE by the VM at once and stays RESERVED after the VM is gone. The IP of
// another address is still refused.
func TestPromoteEphemeralIP(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	const vm = "projects/p1/zones/us-central1-a/instances/vm"

	ip, err := m.ReserveSubnetIP(ctx, subnet, "", vm)
	if err != nil {
		t.Fatal(err)
	}

	if err := insertInternalAddress(ctx, m, "keep", subnet, ip); err != nil {
		t.Fatalf("reserve the IP of a running VM: %v", err)
	}

	if status, users, _ := addressState(t, m, "keep"); status != "IN_USE" || !slices.Equal(users, []string{vm}) {
		t.Fatalf("promoted address: status %s users %v, want IN_USE [%s]", status, users, vm)
	}

	wantCode(t, "a second address on the IP", insertInternalAddress(ctx, m, "again", subnet, ip), cerrors.InvalidArgument)
	wantReason(t, "delete the address in use", m.DeleteGCPAddress(ctx, "p1", leaseRegion, "keep"), driver.GCPReasonResourceInUse)

	m.ReleaseSubnetIP(ctx, subnet, ip, vm)

	if status, users, _ := addressState(t, m, "keep"); status != "RESERVED" || len(users) != 0 {
		t.Fatalf("after the VM is gone: status %s users %v, want RESERVED, none", status, users)
	}

	if other, err := m.ReserveSubnetIP(ctx, subnet, "", "vm2"); err != nil || other == ip {
		t.Fatalf("next ephemeral IP %s err %v, want one other than the reserved %s", other, err, ip)
	}
}

// TestSharedVIP puts two forwarding rules on an address of purpose
// SHARED_LOADBALANCER_VIP. It lists both, refuses a VM, survives a restore and
// is free again only after the last rule. Any other address takes one user.
func TestSharedVIP(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	const (
		rules = "projects/p1/regions/us-central1/forwardingRules/"
		vm    = "projects/p1/zones/us-central1-a/instances/vm"
		vip   = "10.1.0.50"
	)

	body, _ := json.Marshal(map[string]string{
		"name": "vip", "addressType": "INTERNAL", "subnetwork": subnet, "address": vip, "purpose": "SHARED_LOADBALANCER_VIP",
	})
	if err := m.InsertGCPAddress(ctx, driver.GCPAddress{Project: "p1", Scope: leaseRegion, Name: "vip", Body: body}); err != nil {
		t.Fatal(err)
	}

	if err := insertInternalAddress(ctx, m, "single", subnet, "10.1.0.51"); err != nil {
		t.Fatal(err)
	}

	for _, r := range []string{"fr80", "fr443"} {
		if _, err := m.ReserveSubnetIP(ctx, subnet, vip, rules+r); err != nil {
			t.Fatalf("%s on the shared address: %v", r, err)
		}
	}

	_, err := m.ReserveSubnetIP(ctx, subnet, vip, vm)
	wantCode(t, "a VM on the shared address", err, cerrors.InvalidArgument)

	if _, err := m.ReserveSubnetIP(ctx, subnet, "10.1.0.51", rules+"fr80"); err != nil {
		t.Fatal(err)
	}

	_, err = m.ReserveSubnetIP(ctx, subnet, "10.1.0.51", rules+"fr443")
	wantCode(t, "a second rule on an address that is not shared", err, cerrors.InvalidArgument)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	m = vpc.New(leaseOpts())
	if err := m.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if status, users, _ := addressState(t, m, "vip"); status != "IN_USE" || !slices.Equal(users, []string{rules + "fr80", rules + "fr443"}) {
		t.Fatalf("shared address: status %s users %v, want IN_USE by both rules", status, users)
	}

	m.ReleaseSubnetIP(ctx, subnet, vip, rules+"fr80")

	if status, users, _ := addressState(t, m, "vip"); status != "IN_USE" || !slices.Equal(users, []string{rules + "fr443"}) {
		t.Fatalf("after one rule: status %s users %v, want IN_USE by fr443", status, users)
	}

	if _, err := m.ReserveSubnetIP(ctx, subnet, vip, rules+"fr8080"); err != nil {
		t.Fatalf("a rule on the restored shared address: %v", err)
	}

	m.ReleaseSubnetIP(ctx, subnet, vip, rules+"fr8080")
	m.ReleaseSubnetIP(ctx, subnet, vip, rules+"fr443")

	if status, users, _ := addressState(t, m, "vip"); status != "RESERVED" || len(users) != 0 {
		t.Fatalf("after the last rule: status %s users %v, want RESERVED, none", status, users)
	}
}

// TestDeleteSubnetWithLeaseFails refuses to delete a subnetwork while it
// leases an IP, naming the holder, and deletes it once the lease is gone.
func TestDeleteSubnetWithLeaseFails(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	const holder = "projects/p1/zones/us-central1-a/instances/vm"

	ip, err := m.ReserveSubnetIP(ctx, subnet, "", holder)
	if err != nil {
		t.Fatal(err)
	}

	err = m.DeleteSubnet(ctx, subnet)
	wantReason(t, "delete a leased subnetwork", err, driver.GCPReasonResourceInUse)

	if !strings.Contains(err.Error(), "is already being used by '"+holder+"'") {
		t.Fatalf("error %q does not name %s", err, holder)
	}

	if _, err := m.DescribeSubnets(ctx, []string{subnet}); err != nil {
		t.Fatal(err)
	}

	m.ReleaseSubnetIP(ctx, subnet, ip, holder)

	if err := m.DeleteSubnet(ctx, subnet); err != nil {
		t.Fatalf("delete after release: %v", err)
	}
}

// TestConcurrentReservationsAreDistinct creates instances, internal addresses
// and internal forwarding rules in one subnetwork from 64 goroutines. Every
// one gets its own IP of the range; the subnetwork cannot be deleted until all
// of them are gone.
func TestConcurrentReservationsAreDistinct(t *testing.T) {
	ctx := context.Background()
	opts := leaseOpts()
	m, subnet := newLeaseSubnet(t, opts, "10.2.0.0/24")

	gce := gcecompute.New(opts)
	gce.SetNetworkLookup(m)

	lb := gcplb.New(opts)
	lb.SetSubnetIPs(m)

	const n = 64

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		ips = map[string]string{}
		del []func() error
	)

	record := func(who, ip string, undo func() error, err error) {
		mu.Lock()
		defer mu.Unlock()

		if err != nil {
			t.Errorf("%s: %v", who, err)
			return
		}

		if prev, dup := ips[ip]; dup {
			t.Errorf("%s and %s share %s", prev, who, ip)
		}

		ips[ip] = who
		del = append(del, undo)
	}

	for i := range n {
		wg.Add(1)

		go func() {
			defer wg.Done()

			switch i % 3 {
			case 0:
				ip, undo, err := launch(ctx, gce, subnet)
				record(fmt.Sprintf("instance %d", i), ip, undo, err)
			case 1:
				ip, undo, err := reserveAddress(ctx, m, fmt.Sprintf("a%d", i), subnet)
				record(fmt.Sprintf("address %d", i), ip, undo, err)
			default:
				ip, undo, err := createRule(ctx, lb, fmt.Sprintf("fr%d", i), subnet)
				record(fmt.Sprintf("rule %d", i), ip, undo, err)
			}
		}()
	}

	wg.Wait()

	_, cidr, _ := net.ParseCIDR("10.2.0.0/24")
	for ip, who := range ips {
		if !cidr.Contains(net.ParseIP(ip)) {
			t.Errorf("%s got %s outside 10.2.0.0/24", who, ip)
		}
	}

	if len(ips) != n {
		t.Fatalf("%d distinct IPs, want %d", len(ips), n)
	}

	wantReason(t, "delete a subnetwork in use", m.DeleteSubnet(ctx, subnet), driver.GCPReasonResourceInUse)

	for _, undo := range del {
		if err := undo(); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.DeleteSubnet(ctx, subnet); err != nil {
		t.Fatalf("delete after every holder is gone: %v", err)
	}
}

func launch(ctx context.Context, gce *gcecompute.Mock, subnet string) (string, func() error, error) {
	insts, err := gce.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", SubnetID: subnet}, 1)
	if err != nil {
		return "", nil, err
	}

	return insts[0].PrivateIP, func() error { return gce.RemoveInstance(ctx, insts[0].ID) }, nil
}

func reserveAddress(ctx context.Context, m *vpc.Mock, name, subnet string) (string, func() error, error) {
	if err := insertInternalAddress(ctx, m, name, subnet, ""); err != nil {
		return "", nil, err
	}

	a, err := m.GetGCPAddress(ctx, "p1", leaseRegion, name)
	if err != nil {
		return "", nil, err
	}

	var body struct {
		Address string `json:"address"`
	}

	if err := json.Unmarshal(a.Body, &body); err != nil {
		return "", nil, err
	}

	return body.Address, func() error { return m.DeleteGCPAddress(ctx, "p1", leaseRegion, name) }, nil
}

func createRule(ctx context.Context, lb *gcplb.Mock, name, subnet string) (string, func() error, error) {
	info, err := lb.CreateLoadBalancer(ctx, lbdriver.LBConfig{Name: name, Type: "network", Tags: map[string]string{
		lbdriver.GCPRuleSchemeTag: "INTERNAL", lbdriver.GCPRuleScopeTag: leaseRegion, lbdriver.GCPRuleSubnetworkTag: subnet,
		lbdriver.GCPRuleNameTag: name, lbdriver.GCPRuleProjectTag: "p1",
	}})
	if err != nil {
		return "", nil, err
	}

	return info.Tags[lbdriver.GCPRuleIPAddressTag], func() error { return lb.DeleteLoadBalancer(ctx, info.ARN) }, nil
}

// An address an instance has as external IP cannot be deleted.
func TestDeleteExternalAddressInUse(t *testing.T) {
	ctx := t.Context()
	opts := leaseOpts()
	m, gce := vpc.New(opts), gcecompute.New(opts)
	m.SetInstances(gce)

	for scope, ip := range map[string]string{leaseRegion: "34.1.1.1", "global": "34.1.1.2"} {
		err := m.InsertGCPAddress(ctx, driver.GCPAddress{
			Project: "p1", Scope: scope, Name: "ext", Body: json.RawMessage(`{"name":"ext","address":"` + ip + `"}`),
		})
		if err != nil {
			t.Fatal(err)
		}

		insts, err := gce.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", Tags: map[string]string{
			computedriver.GCPNameTag: "vm", computedriver.GCPZoneTag: "us-central1-a",
			computedriver.GCPAccessConfigsTag: `[{"natIP":"` + ip + `"}]`,
		}}, 1)
		if err != nil {
			t.Fatal(err)
		}

		path := "projects/p1/global/addresses/ext"
		if scope != "global" {
			path = "projects/p1/regions/" + scope + "/addresses/ext"
		}

		used, _ := cerrors.DetailOf[driver.GCPInUse](m.DeleteGCPAddress(ctx, "p1", scope, "ext"))
		if used != (driver.GCPInUse{Kind: "address", Resource: path, User: "projects/p1/zones/us-central1-a/instances/vm"}) {
			t.Errorf("%s: %+v", scope, used)
		}

		if err := gce.TerminateInstances(ctx, []string{insts[0].ID}); err != nil {
			t.Fatal(err)
		}

		if err := gce.RemoveInstance(ctx, insts[0].ID); err != nil {
			t.Fatal(err)
		}

		if err := m.DeleteGCPAddress(ctx, "p1", scope, "ext"); err != nil {
			t.Errorf("%s: delete once it is free: %v", scope, err)
		}
	}
}
