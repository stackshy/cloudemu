package vpc_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestCreationTimestampFollowsClock: networks, subnetworks, firewalls, routes,
// routers and addresses read back the provider clock's time at insert, and a
// router keeps it across an update.
func TestCreationTimestampFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2021, 1, 2, 3, 4, 5, 0, time.UTC))
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithClock(fc))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		Networking: cloudP.VPC, Compute: cloudP.GCE, Clock: fc, Operations: cloudP.Operations,
	}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	opts := sdkconfig.GCP(ts.URL, ts.Client(), "")
	network := "projects/" + testProject + "/global/networks/clock-net"
	c := newClockClients(ctx, t, opts)

	steps := []struct {
		what   string
		insert func() (*gcpcompute.Operation, error)
		get    func() (string, error)
	}{
		{"network", func() (*gcpcompute.Operation, error) {
			return c.nets.Insert(ctx, &computepb.InsertNetworkRequest{Project: testProject, NetworkResource: &computepb.Network{
				Name: ptrStr("clock-net"), AutoCreateSubnetworks: new(bool),
			}})
		}, func() (string, error) {
			n, err := c.nets.Get(ctx, &computepb.GetNetworkRequest{Project: testProject, Network: "clock-net"})
			return n.GetCreationTimestamp(), err
		}},
		{"subnetwork", func() (*gcpcompute.Operation, error) {
			return c.subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion,
				SubnetworkResource: &computepb.Subnetwork{Name: ptrStr("clock-sub"), Network: ptrStr(network), IpCidrRange: ptrStr("10.9.0.0/24")}})
		}, func() (string, error) {
			s, err := c.subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "clock-sub"})
			return s.GetCreationTimestamp(), err
		}},
		{"firewall", func() (*gcpcompute.Operation, error) {
			return c.fws.Insert(ctx, &computepb.InsertFirewallRequest{Project: testProject, FirewallResource: &computepb.Firewall{
				Name: ptrStr("clock-fw"), Network: ptrStr(network), Allowed: []*computepb.Allowed{{IPProtocol: ptrStr("tcp")}},
			}})
		}, func() (string, error) {
			f, err := c.fws.Get(ctx, &computepb.GetFirewallRequest{Project: testProject, Firewall: "clock-fw"})
			return f.GetCreationTimestamp(), err
		}},
		{"route", func() (*gcpcompute.Operation, error) {
			return c.routes.Insert(ctx, &computepb.InsertRouteRequest{Project: testProject, RouteResource: &computepb.Route{
				Name: ptrStr("clock-route"), Network: ptrStr(network), DestRange: ptrStr("192.168.0.0/16"),
				NextHopGateway: ptrStr("projects/" + testProject + "/global/gateways/default-internet-gateway"),
			}})
		}, func() (string, error) {
			r, err := c.routes.Get(ctx, &computepb.GetRouteRequest{Project: testProject, Route: "clock-route"})
			return r.GetCreationTimestamp(), err
		}},
		{"router", func() (*gcpcompute.Operation, error) {
			return c.routers.Insert(ctx, &computepb.InsertRouterRequest{Project: testProject, Region: testRegion,
				RouterResource: &computepb.Router{Name: ptrStr("clock-router"), Network: ptrStr(network)}})
		}, func() (string, error) {
			r, err := c.routers.Get(ctx, &computepb.GetRouterRequest{Project: testProject, Region: testRegion, Router: "clock-router"})
			return r.GetCreationTimestamp(), err
		}},
		{"address", func() (*gcpcompute.Operation, error) {
			return c.addrs.Insert(ctx, &computepb.InsertGlobalAddressRequest{Project: testProject, AddressResource: &computepb.Address{
				Name: ptrStr("clock-addr"),
			}})
		}, func() (string, error) {
			a, err := c.addrs.Get(ctx, &computepb.GetGlobalAddressRequest{Project: testProject, Address: "clock-addr"})
			return a.GetCreationTimestamp(), err
		}},
	}

	wants := make([]string, len(steps))

	for i, s := range steps {
		wants[i] = fc.Now().UTC().Format(time.RFC3339)
		awaitOp(ctx, t, s.what, s.insert)
		fc.Advance(time.Hour)
	}

	op, err := c.routers.Update(ctx, &computepb.UpdateRouterRequest{Project: testProject, Region: testRegion, Router: "clock-router",
		RouterResource: &computepb.Router{Name: ptrStr("clock-router"), Network: ptrStr(network), Description: ptrStr("v2")}})
	awaitOp(ctx, t, "router update", func() (*gcpcompute.Operation, error) { return op, err })

	for i, s := range steps {
		got, err := s.get()
		if err != nil {
			t.Fatalf("get %s: %v", s.what, err)
		}

		if got != wants[i] {
			t.Errorf("%s creationTimestamp = %q, want %q", s.what, got, wants[i])
		}
	}
}

type clockClients struct {
	nets    *gcpcompute.NetworksClient
	subs    *gcpcompute.SubnetworksClient
	fws     *gcpcompute.FirewallsClient
	routes  *gcpcompute.RoutesClient
	routers *gcpcompute.RoutersClient
	addrs   *gcpcompute.GlobalAddressesClient
}

func newClockClients(ctx context.Context, t *testing.T, opts []option.ClientOption) *clockClients {
	t.Helper()

	var (
		c   clockClients
		err error
	)

	fail := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}

	c.nets, err = gcpcompute.NewNetworksRESTClient(ctx, opts...)
	fail(err)
	c.subs, err = gcpcompute.NewSubnetworksRESTClient(ctx, opts...)
	fail(err)
	c.fws, err = gcpcompute.NewFirewallsRESTClient(ctx, opts...)
	fail(err)
	c.routes, err = gcpcompute.NewRoutesRESTClient(ctx, opts...)
	fail(err)
	c.routers, err = gcpcompute.NewRoutersRESTClient(ctx, opts...)
	fail(err)
	c.addrs, err = gcpcompute.NewGlobalAddressesRESTClient(ctx, opts...)
	fail(err)

	t.Cleanup(func() {
		_ = c.nets.Close()
		_ = c.subs.Close()
		_ = c.fws.Close()
		_ = c.routes.Close()
		_ = c.routers.Close()
		_ = c.addrs.Close()
	})

	return &c
}

func awaitOp(ctx context.Context, t *testing.T, what string, call func() (*gcpcompute.Operation, error)) {
	t.Helper()

	op, err := call()
	if err != nil {
		t.Fatalf("insert %s: %v", what, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("wait %s: %v", what, err)
	}
}
