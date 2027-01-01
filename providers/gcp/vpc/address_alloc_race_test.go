package vpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcplb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// midCallWait is how long a call made in the middle of another may take before
// it counts as waiting for that other call.
const midCallWait = 200 * time.Millisecond

// midCall is a context that starts fn the first time the callee reads a value
// from it, which the VPC provider does between its name check and its lease. It
// waits for fn to return, or to block on the outer call.
type midCall struct {
	context.Context
	once *sync.Once
	fn   func()
	done chan struct{}
}

func newMidCall(fn func()) *midCall {
	return &midCall{Context: context.Background(), once: &sync.Once{}, fn: fn, done: make(chan struct{})}
}

func (c *midCall) Value(key any) any {
	c.once.Do(func() {
		go func() {
			defer close(c.done)
			c.fn()
		}()

		select {
		case <-c.done:
		case <-time.After(midCallWait):
		}
	})

	return c.Context.Value(key)
}

// TestInsertSameAddressTwiceKeepsLease inserts an address while an insert of
// the same name and IP is between its name check and its lease. One of the two
// wins, and the winner's IP stays leased.
func TestInsertSameAddressTwiceKeepsLease(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	const ip = "10.1.0.40"

	var second error

	mid := newMidCall(func() { second = insertInternalAddress(ctx, m, "a", subnet, ip) })
	first := insertInternalAddress(mid, m, "a", subnet, ip)

	<-mid.done

	codes := []cerrors.Code{cerrors.GetCode(first), cerrors.GetCode(second)}
	slices.Sort(codes)

	if codes[0] != cerrors.OK || codes[1] != cerrors.AlreadyExists {
		t.Fatalf("two inserts of one name: %v and %v, want one AlreadyExists", first, second)
	}

	wantCode(t, "another address with the IP of a", insertInternalAddress(ctx, m, "b", subnet, ip), cerrors.InvalidArgument)
}

// TestConcurrentSameAddressInserts races many inserts of one name and IP: one
// wins each round and keeps its IP.
func TestConcurrentSameAddressInserts(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/16")

	for i := range 200 {
		ip := fmt.Sprintf("10.1.%d.%d", 1+i/200, 10+i%200)
		name := fmt.Sprintf("a%d", i)

		var wg sync.WaitGroup

		for range 4 {
			wg.Add(1)

			go func() {
				defer wg.Done()

				_ = insertInternalAddress(ctx, m, name, subnet, ip)
			}()
		}

		wg.Wait()

		wantCode(t, "second address on "+ip, insertInternalAddress(ctx, m, name+"-b", subnet, ip), cerrors.InvalidArgument)
	}
}

// TestAddressUsageFollowsLease restores a snapshot whose stored address says
// RESERVED although a VM leases its IP. The lease decides: the address reads
// IN_USE with the VM in users.
func TestAddressUsageFollowsLease(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	const vm = "projects/p1/zones/us-central1-a/instances/vm-new"

	if err := insertInternalAddress(ctx, m, "ip", subnet, "10.1.0.9"); err != nil {
		t.Fatal(err)
	}

	unused, err := m.GetGCPAddress(ctx, "p1", leaseRegion, "ip")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.ReserveSubnetIP(ctx, subnet, "10.1.0.9", vm); err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	var snap map[string]any
	if err := json.Unmarshal(data.State, &snap); err != nil {
		t.Fatal(err)
	}

	stale := map[string]driver.GCPAddress{"p1/" + leaseRegion + "/ip": *unused}
	snap["addresses"] = stale

	if data.State, err = json.Marshal(snap); err != nil {
		t.Fatal(err)
	}

	restored := vpc.New(leaseOpts())
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	status, users, _ := addressState(t, restored, "ip")
	if status != "IN_USE" || !slices.Equal(users, []string{vm}) {
		t.Fatalf("status %s users %v while %s holds the lease", status, users, vm)
	}

	all, err := restored.ListGCPAddresses(ctx, "p1", leaseRegion)
	if err != nil || len(all) != 1 {
		t.Fatalf("list: %d addresses, err %v", len(all), err)
	}

	var listed struct {
		Status string `json:"status"`
	}

	if err := json.Unmarshal(all[0].Body, &listed); err != nil || listed.Status != "IN_USE" {
		t.Fatalf("listed status %q err %v, want IN_USE", listed.Status, err)
	}
}

// TestLeaseWhileLabelling leases and releases IPs while the subnetwork's labels
// and range change. It proves the lease path never reads a record another call
// is writing; run it with -race.
func TestLeaseWhileLabelling(t *testing.T) {
	ctx := context.Background()
	m, subnet := newLeaseSubnet(t, leaseOpts(), "10.1.0.0/24")

	var wg sync.WaitGroup

	for _, fn := range []func(i int) error{
		func(i int) error {
			ip, err := m.ReserveSubnetIP(ctx, subnet, "", fmt.Sprintf("vm%d", i))
			m.ReleaseSubnetIP(ctx, subnet, ip, fmt.Sprintf("vm%d", i))

			return err
		},
		func(i int) error { return m.UpdateSubnetTags(ctx, subnet, map[string]string{"n": fmt.Sprint(i)}) },
		func(int) error { return m.RemoveSubnetTags(ctx, subnet, []string{"n"}) },
		func(int) error { return m.PatchGCPSubnet(ctx, subnet, driver.GCPSubnetPatch{CIDRBlock: "10.1.0.0/20"}) },
	} {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range 200 {
				if err := fn(i); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}

	wg.Wait()
}

// autoNetwork creates a network with n auto subnetworks and returns its id and
// theirs.
func autoNetwork(t *testing.T, m *vpc.Mock, n int) (network string, subnets []string) {
	t.Helper()

	ctx := context.Background()

	v, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.128.0.0/9", Tags: map[string]string{driver.GCPNetworkNameTag: "auto"}})
	if err != nil {
		t.Fatal(err)
	}

	for i := range n {
		s, err := m.CreateSubnet(ctx, driver.SubnetConfig{
			VPCID: v.ID, CIDRBlock: fmt.Sprintf("10.%d.0.0/20", 128+i), AvailabilityZone: fmt.Sprintf("region-%d", i),
			Tags: map[string]string{driver.GCPAutoSubnetTag: "true", "cloudemu:gcpSubnetName": "auto"},
		})
		if err != nil {
			t.Fatal(err)
		}

		subnets = append(subnets, s.ID)
	}

	return v.ID, subnets
}

// TestDeleteNetworkAllOrNothing deletes an auto mode network. While one
// subnetwork leases an IP the delete is refused, names the holder and removes
// nothing; then the network goes together with its subnetworks.
func TestDeleteNetworkAllOrNothing(t *testing.T) {
	ctx := context.Background()
	m := vpc.New(leaseOpts())
	lb := gcplb.New(leaseOpts())
	lb.SetSubnetIPs(m)

	network, subnets := autoNetwork(t, m, 20)

	_, undo, err := createRule(ctx, lb, "fr", subnets[10])
	if err != nil {
		t.Fatal(err)
	}

	err = m.DeleteVPC(ctx, network)
	wantReason(t, "delete a network with a leased IP", err, driver.GCPReasonResourceInUse)

	const want = "The network resource 'projects/p1/global/networks/auto' is already being used by " +
		"'projects/p1/regions/us-central1/forwardingRules/fr'"
	if msg := cerrors.Message(err); msg != want {
		t.Fatalf("message %q, want %q", msg, want)
	}

	if left, err := m.DescribeSubnets(ctx, nil); err != nil || len(left) != len(subnets) {
		t.Fatalf("a refused delete left %d of %d subnetworks, err %v", len(left), len(subnets), err)
	}

	if err := undo(); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteVPC(ctx, network); err != nil {
		t.Fatal(err)
	}

	if left, err := m.DescribeSubnets(ctx, nil); err != nil || len(left) != 0 {
		t.Fatalf("%d subnetworks outlive their network, err %v", len(left), err)
	}
}
