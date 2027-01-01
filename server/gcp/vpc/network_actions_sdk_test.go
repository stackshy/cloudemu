package vpc_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/iterator"
)

func TestSDKNetworkActions(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	nets := newNetClient(t, ts.URL, ts.Client())
	fws := newFwClient(t, ts.URL, ts.Client())

	insertNet(t, ctx, nets, "n1")
	insertNet(t, ctx, nets, "n2")

	for _, fw := range []struct {
		name, net string
		prio      int32
	}{{"fw-b", "n1", 1000}, {"fw-a", "n1", 100}, {"fw-other", "n2", 1000}} {
		op, err := fws.Insert(ctx, &computepb.InsertFirewallRequest{Project: testProject, FirewallResource: &computepb.Firewall{
			Name: ptrStr(fw.name), Network: ptrStr("global/networks/" + fw.net), Priority: &fw.prio,
			Allowed: []*computepb.Allowed{{IPProtocol: ptrStr("tcp")}},
		}})
		waitFwOp(t, ctx, op, err)
	}

	got, err := nets.GetEffectiveFirewalls(ctx, &computepb.GetEffectiveFirewallsNetworkRequest{
		Project: testProject, Network: "n1",
	})
	if err != nil {
		t.Fatalf("GetEffectiveFirewalls: %v", err)
	}

	if len(got.GetFirewalls()) != 2 || got.GetFirewalls()[0].GetName() != "fw-a" || got.GetFirewalls()[1].GetName() != "fw-b" {
		t.Fatalf("effective firewalls = %v, want [fw-a fw-b] by priority", got.GetFirewalls())
	}

	if _, err := nets.GetEffectiveFirewalls(ctx, &computepb.GetEffectiveFirewallsNetworkRequest{
		Project: testProject, Network: "ghost",
	}); err == nil {
		t.Error("GetEffectiveFirewalls on a missing network succeeded")
	}
}

func TestSDKSwitchToCustomMode(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	nets := newNetClient(t, ts.URL, ts.Client())

	mustInsertNetwork(t, ctx, nets, &computepb.Network{Name: ptrStr("auto-net"), AutoCreateSubnetworks: ptrBool(true)})

	op, err := nets.SwitchToCustomMode(ctx, &computepb.SwitchToCustomModeNetworkRequest{Project: testProject, Network: "auto-net"})
	if err != nil {
		t.Fatalf("SwitchToCustomMode: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}

	n, err := nets.Get(ctx, &computepb.GetNetworkRequest{Project: testProject, Network: "auto-net"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if n.GetAutoCreateSubnetworks() {
		t.Error("autoCreateSubnetworks still true after switchToCustomMode")
	}

	if len(n.GetSubnetworks()) == 0 {
		t.Error("the auto subnetworks must survive the switch")
	}

	// The retained subnetworks now block the network delete.
	if _, err := nets.Delete(ctx, &computepb.DeleteNetworkRequest{Project: testProject, Network: "auto-net"}); err == nil {
		t.Error("custom-mode network with subnetworks was deleted")
	}

	// A second switch, and a switch of a custom network, are rejected.
	if _, err := nets.SwitchToCustomMode(ctx, &computepb.SwitchToCustomModeNetworkRequest{
		Project: testProject, Network: "auto-net",
	}); err == nil {
		t.Error("switchToCustomMode on a custom network succeeded")
	}
}

func TestSystemRoutes(t *testing.T) {
	ts := newGCPNetServer(t)
	deleteDefaultNetwork(t, ts)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed: %d %v", st, b)
	}

	routes := func() map[string]map[string]any {
		st, b := rawCall(t, ts, "GET", "global/routes", "")
		wantCode(t, "list routes", st, 200, b)

		out := map[string]map[string]any{}

		items, _ := b["items"].([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			out[m["destRange"].(string)] = m
		}

		return out
	}

	got := routes()

	inet := got["0.0.0.0/0"]
	if inet == nil {
		t.Fatalf("new network has no default internet route: %v", got)
	}

	name, _ := inet["name"].(string)
	if !strings.HasPrefix(name, "default-route-") || !strings.HasSuffix(inet["nextHopGateway"].(string), "/gateways/default-internet-gateway") {
		t.Errorf("default route = %v", inet)
	}

	if st, b := rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.1.0.0/24","secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"10.50.0.0/16"}]}`); st != 200 {
		t.Fatalf("subnet: %d %s", st, errMessage(b))
	}

	got = routes()

	for _, cidr := range []string{"10.1.0.0/24", "10.50.0.0/16"} {
		r := got[cidr]
		if r == nil || !strings.HasPrefix(r["name"].(string), "default-route-") || r["priority"] != float64(0) {
			t.Fatalf("no local route for %s: %v", cidr, got)
		}
	}

	// A system route reads back by name, and a subnet's local route cannot be deleted.
	subName := got["10.1.0.0/24"]["name"].(string)

	st, b := rawCall(t, ts, "GET", "global/routes/"+subName, "")
	wantCode(t, "get system route", st, 200, b)

	st, b = rawCall(t, ts, "DELETE", "global/routes/"+subName, "")
	wantCode(t, "delete local route", st, 400, b)

	// The default internet route can be deleted (delete_default_routes_on_create).
	st, b = rawCall(t, ts, "DELETE", "global/routes/"+name, "")
	wantCode(t, "delete default route", st, 200, b)

	if routes()["0.0.0.0/0"] != nil {
		t.Error("default internet route still listed after delete")
	}

	st, b = rawCall(t, ts, "GET", "global/routes/"+name, "")
	wantCode(t, "get deleted default route", st, 404, b)

	// Deleting the subnet removes its routes; the network delete is then allowed.
	st, b = rawCall(t, ts, "DELETE", "regions/us-central1/subnetworks/s1", "")
	wantCode(t, "delete subnet", st, 200, b)

	if got = routes(); len(got) != 0 {
		t.Errorf("routes left after subnet delete: %v", got)
	}

	st, b = rawCall(t, ts, "DELETE", "global/networks/n1", "")
	wantCode(t, "delete network", st, 200, b)
}

func TestNetworkDeleteBlockedByDependents(t *testing.T) {
	ts := newGCPNetServer(t)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed: %d %v", st, b)
	}

	deps := []struct{ name, path, body, delPath string }{
		{"route", "global/routes",
			`{"name":"r1","network":"global/networks/n1","destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1"}`, "global/routes/r1"},
		{"router", "regions/us-central1/routers",
			`{"name":"rt1","network":"global/networks/n1"}`, "regions/us-central1/routers/rt1"},
		{"peering address", "global/addresses",
			`{"name":"psa","purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16,"network":"global/networks/n1"}`,
			"global/addresses/psa"},
	}

	for _, d := range deps {
		if st, b := rawCall(t, ts, "POST", d.path, d.body); st != 200 {
			t.Fatalf("%s: %d %s", d.name, st, errMessage(b))
		}

		st, b := rawCall(t, ts, "DELETE", "global/networks/n1", "")
		wantCode(t, "delete with "+d.name, st, 400, b)

		e, _ := b["error"].(map[string]any)
		errs, _ := e["errors"].([]any)

		first, _ := errs[0].(map[string]any)
		if first["reason"] != "resourceInUseByAnotherResource" || !strings.Contains(errMessage(b), d.delPath) {
			t.Errorf("%s: error = %v", d.name, b)
		}

		st, b = rawCall(t, ts, "DELETE", d.delPath, "")
		wantCode(t, "remove "+d.name, st, 200, b)
	}

	st, b := rawCall(t, ts, "DELETE", "global/networks/n1", "")
	wantCode(t, "delete empty network", st, 200, b)
}

func TestSDKListPeeringRoutes(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	nets := newNetClient(t, ts.URL, ts.Client())
	subs := newSubClient(t, ts.URL, ts.Client())

	insertNet(t, ctx, nets, "a")
	insertNet(t, ctx, nets, "b")

	for _, s := range []struct{ name, net, cidr string }{{"sa", "a", "10.1.0.0/24"}, {"sb", "b", "10.2.0.0/24"}} {
		op, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{
			Project: testProject, Region: testRegion, SubnetworkResource: &computepb.Subnetwork{
				Name: ptrStr(s.name), Network: ptrStr("global/networks/" + s.net), IpCidrRange: ptrStr(s.cidr),
			},
		})
		if err != nil {
			t.Fatalf("subnet: %v", err)
		}

		if err := op.Wait(ctx); err != nil {
			t.Fatalf("subnet wait: %v", err)
		}
	}

	list := func(net, direction string) []*computepb.ExchangedPeeringRoute {
		req := &computepb.ListPeeringRoutesNetworksRequest{Project: testProject, Network: net}
		if direction != "" {
			req.Direction = &direction
		}

		var out []*computepb.ExchangedPeeringRoute

		it := nets.ListPeeringRoutes(ctx, req)
		for {
			r, err := it.Next()
			if err == iterator.Done {
				return out
			}

			if err != nil {
				t.Fatalf("ListPeeringRoutes: %v", err)
			}

			out = append(out, r)
		}
	}

	if got := list("a", ""); len(got) != 0 {
		t.Fatalf("routes before peering = %v", got)
	}

	for _, p := range [][2]string{{"a", "b"}, {"b", "a"}} {
		st, b := rawCall(t, ts, "POST", "global/networks/"+p[0]+"/addPeering",
			`{"networkPeering":{"name":"p-`+p[0]+`","network":"global/networks/`+p[1]+`"}}`)
		wantCode(t, "addPeering", st, 200, b)
	}

	in := list("a", "")
	if len(in) != 1 || in[0].GetDestRange() != "10.2.0.0/24" || !in[0].GetImported() || in[0].GetType() != "SUBNET_PEERING_ROUTE" {
		t.Fatalf("incoming = %v", in)
	}

	out := list("a", "OUTGOING")
	if len(out) != 1 || out[0].GetDestRange() != "10.1.0.0/24" || out[0].GetImported() {
		t.Fatalf("outgoing = %v", out)
	}
}

func TestPeeringAddressAlignedRange(t *testing.T) {
	ts := newGCPNetServer(t)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed: %d %v", st, b)
	}

	// An existing subnetwork range is skipped by the allocator.
	if st, b := rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.0.0.0/16"}`); st != 200 {
		t.Fatalf("subnet: %d %s", st, errMessage(b))
	}

	seen := map[string]bool{}

	for _, name := range []string{"psa-1", "psa-2"} {
		st, b := rawCall(t, ts, "POST", "global/addresses",
			`{"name":"`+name+`","purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16,"network":"global/networks/n1"}`)
		wantCode(t, name, st, 200, b)

		st, b = rawCall(t, ts, "GET", "global/addresses/"+name, "")
		wantCode(t, "get "+name, st, 200, b)

		addr, _ := b["address"].(string)
		if !strings.HasSuffix(addr, ".0.0") || addr == "10.0.0.0" || seen[addr] {
			t.Errorf("%s address = %q, want a free aligned /16 network address", name, addr)
		}

		seen[addr] = true
	}
}

// TestNetworkDeleteBlockedByPeering (GCP-100): a network cannot be deleted
// while it has a peering. The peering the other network keeps to it does not
// block the delete.
func TestNetworkDeleteBlockedByPeering(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "pd-a")
	insertCustomNet(ctx, t, svc, "pd-b")

	if err := addPeeringTo(ctx, svc, "pd-a", "p1", "pd-b", false); err != nil {
		t.Fatalf("addPeering p1: %v", err)
	}

	if err := addPeeringTo(ctx, svc, "pd-b", "p2", "pd-a", false); err != nil {
		t.Fatalf("addPeering p2: %v", err)
	}

	_, err := svc.Networks.Delete(testProject, "pd-a").Context(ctx).Do()
	wantStatus(t, "delete peered network", err, http.StatusBadRequest)

	if !strings.Contains(err.Error(), "resourceInUseByAnotherResource") || !strings.Contains(err.Error(), "p1") {
		t.Errorf("error = %v, want resourceInUseByAnotherResource naming p1", err)
	}

	wantPeering(ctx, t, svc, "pd-a", "p1", "ACTIVE")

	if _, err := svc.Networks.RemovePeering(testProject, "pd-a", &computev1.NetworksRemovePeeringRequest{
		Name: "p1",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("removePeering p1: %v", err)
	}

	if _, err := svc.Networks.Delete(testProject, "pd-a").Context(ctx).Do(); err != nil {
		t.Fatalf("delete after removePeering: %v", err)
	}

	wantPeering(ctx, t, svc, "pd-b", "p2", "INACTIVE")
}

// TestListPeeringRoutesPagesDuplicateRanges (GCP-125): every peering exports the
// same ranges, and one-item pages must still return every route once.
func TestListPeeringRoutesPagesDuplicateRanges(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "hub", "10.1.0.0/24")

	for spoke, cidr := range map[string]string{"sa": "10.254.0.0/24", "sb": "10.254.1.0/24"} {
		insertCustomNet(ctx, t, svc, spoke, cidr)

		if err := addPeeringTo(ctx, svc, "hub", "to-"+spoke, spoke, false); err != nil {
			t.Fatalf("addPeering hub to %s: %v", spoke, err)
		}

		if err := addPeeringTo(ctx, svc, spoke, "to-hub", "hub", false); err != nil {
			t.Fatalf("addPeering %s to hub: %v", spoke, err)
		}
	}

	for direction, want := range map[string][]string{
		"INCOMING": {"10.254.0.0/24", "10.254.1.0/24"}, "OUTGOING": {"10.1.0.0/24", "10.1.0.0/24"},
	} {
		var got []string

		err := svc.Networks.ListPeeringRoutes(testProject, "hub").Direction(direction).MaxResults(1).
			Pages(ctx, func(page *computev1.ExchangedPeeringRoutesList) error {
				if len(page.Items) != 1 {
					t.Errorf("%s: page has %d routes, want 1", direction, len(page.Items))
				}

				for _, r := range page.Items {
					got = append(got, r.DestRange)
				}

				return nil
			})
		if err != nil {
			t.Fatalf("%s: %v", direction, err)
		}

		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%s: routes = %v, want %v", direction, got, want)
		}
	}
}
