package vpc_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"
)

func TestSDKRouterStatusAndAggregatedList(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")
	routers := newRoutersClient(t, ts)

	for _, r := range []struct{ region, name string }{{"us-central1", "rt-a"}, {"europe-west1", "rt-b"}} {
		st, b := rawCall(t, ts, "POST", "regions/"+r.region+"/routers", `{"name":"`+r.name+`","network":"global/networks/n1"}`)
		wantCode(t, "insert "+r.name, st, 200, b)
	}

	if st, b := rawCall(t, ts, "PATCH", "regions/us-central1/routers/rt-a",
		`{"nats":[{"name":"nat1","natIpAllocateOption":"AUTO_ONLY","sourceSubnetworkIpRangesToNat":"ALL_SUBNETWORKS_ALL_IP_RANGES"}]}`); st != 200 {
		t.Fatalf("add nat: %d %s", st, errMessage(b))
	}

	status, err := routers.GetRouterStatus(ctx, &computepb.GetRouterStatusRouterRequest{
		Project: testProject, Region: "us-central1", Router: "rt-a",
	})
	if err != nil {
		t.Fatalf("GetRouterStatus: %v", err)
	}

	res := status.GetResult()
	if res.GetNetwork() == "" || len(res.GetNatStatus()) != 1 || res.GetNatStatus()[0].GetName() != "nat1" ||
		len(res.GetNatStatus()[0].GetAutoAllocatedNatIps()) != 1 {
		t.Fatalf("router status = %v", res)
	}

	it := routers.GetNatMappingInfo(ctx, &computepb.GetNatMappingInfoRoutersRequest{
		Project: testProject, Region: "us-central1", Router: "rt-a",
	})
	if _, err := it.Next(); err != iterator.Done {
		t.Errorf("GetNatMappingInfo first = %v, want an empty list", err)
	}

	if _, err := routers.GetRouterStatus(ctx, &computepb.GetRouterStatusRouterRequest{
		Project: testProject, Region: "us-central1", Router: "ghost",
	}); err == nil {
		t.Error("GetRouterStatus on a missing router succeeded")
	}

	byRegion := map[string]int{}

	agg := routers.AggregatedList(ctx, &computepb.AggregatedListRoutersRequest{Project: testProject})
	for {
		p, err := agg.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("AggregatedList: %v", err)
		}

		byRegion[p.Key] = len(p.Value.GetRouters())
	}

	if byRegion["regions/us-central1"] != 1 || byRegion["regions/europe-west1"] != 1 {
		t.Errorf("aggregated routers = %v", byRegion)
	}
}

func TestRouterPutReplacesAndUnknownActions(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	st, b := rawCall(t, ts, "POST", "regions/us-central1/routers",
		`{"name":"rt","description":"keep me","network":"global/networks/n1"}`)
	wantCode(t, "insert", st, 200, b)

	// A router with no network is rejected, and one on a missing network 404s.
	st, b = rawCall(t, ts, "POST", "regions/us-central1/routers", `{"name":"rt-nonet"}`)
	wantCode(t, "no network", st, 400, b)

	st, b = rawCall(t, ts, "POST", "regions/us-central1/routers", `{"name":"rt-ghost","network":"global/networks/ghost"}`)
	wantCode(t, "missing network", st, 404, b)

	st, b = rawCall(t, ts, "PUT", "regions/us-central1/routers/rt", `{"name":"rt","network":"global/networks/n1"}`)
	wantCode(t, "put", st, 200, b)

	if b["operationType"] != "update" {
		t.Errorf("operationType = %v, want update", b["operationType"])
	}

	_, got := rawCall(t, ts, "GET", "regions/us-central1/routers/rt", "")
	if got["description"] != nil {
		t.Errorf("PUT kept a field the body omitted: %v", got["description"])
	}

	for _, p := range []string{"global/firewalls/x/getIamPolicy", "global/routes/x/getIamPolicy", "regions/us-central1/routers/rt/getIamPolicy"} {
		if st, _ := rawCall(t, ts, "GET", p, ""); st != 404 {
			t.Errorf("GET %s status = %d, want 404", p, st)
		}
	}
}

// TestRouterNetworkImmutable (GCP-115): neither patch nor update may move a
// router to another network or clear its network, while a body that repeats the
// current network is accepted.
func TestRouterNetworkImmutable(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, n := range []string{"rn-a", "rn-b"} {
		st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"`+n+`","autoCreateSubnetworks":false}`)
		wantCode(t, "seed "+n, st, 200, b)
	}

	const router = "regions/us-central1/routers/rt"

	st, b := rawCall(t, ts, "POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/rn-a"}`)
	wantCode(t, "insert", st, 200, b)

	_, got := rawCall(t, ts, "GET", router, "")
	link, _ := got["network"].(string)

	for _, method := range []string{"PATCH", "PUT"} {
		for _, network := range []string{
			`"global/networks/rn-b"`,
			`"projects/other/global/networks/rn-a"`, `""`, `null`,
		} {
			st, b = rawCall(t, ts, method, router, `{"name":"rt","network":`+network+`}`)
			wantCode(t, method+" network "+network, st, 400, b)

			if !strings.Contains(errMessage(b), "resource.network") {
				t.Errorf("%s %s: message %q, want it to name resource.network", method, network, errMessage(b))
			}
		}

		// An update first looks the network up, so a missing one is not found.
		if method == "PUT" {
			st, b = rawCall(t, ts, method, router, `{"name":"rt","network":"global/networks/ghost"}`)
			wantCode(t, "PUT a missing network", st, 404, b)
		}

		for _, network := range []string{link, "projects/" + testProject + "/global/networks/rn-a", "global/networks/rn-a"} {
			st, b = rawCall(t, ts, method, router, `{"name":"rt","description":"d","network":"`+network+`"}`)
			wantCode(t, method+" same network "+network, st, 200, b)
		}
	}

	st, b = rawCall(t, ts, "PATCH", router, `{"description":"only"}`)
	wantCode(t, "patch without network", st, 200, b)

	if _, got = rawCall(t, ts, "GET", router, ""); got["network"] != link || got["description"] != "only" {
		t.Errorf("network = %v, description = %v, want %s and only", got["network"], got["description"], link)
	}
}

// TestRouterFieldValidation (GCP-116): insert, patch and update accept only an
// ASN Cloud Router can use and a documented natIpAllocateOption.
func TestRouterFieldValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"rv-n","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	st, b = rawCall(t, ts, "POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/rv-n"}`)
	wantCode(t, "seed router", st, 200, b)

	calls := []struct{ method, path, name string }{
		{"POST", "regions/us-central1/routers", "new"},
		{"PATCH", "regions/us-central1/routers/rt", "rt"},
		{"PUT", "regions/us-central1/routers/rt", "rt"},
	}

	send := func(method, path, name, fields string) (int, map[string]any) {
		return rawCall(t, ts, method, path, `{"name":"`+name+`","network":"global/networks/rv-n",`+fields+`}`)
	}

	for _, c := range calls {
		for _, asn := range []string{"0", "1", "16549", "64511", "65535", "4199999999", "4294967295"} {
			st, b := send(c.method, c.path, c.name, `"bgp":{"asn":`+asn+`}`)
			wantCode(t, c.method+" asn "+asn, st, 400, b)

			if want := "'resource.bgp.asn': '" + asn + "'"; !strings.Contains(errMessage(b), want) {
				t.Errorf("%s asn %s: message %q, want it to contain %q", c.method, asn, errMessage(b), want)
			}
		}

		st, b := send(c.method, c.path, c.name,
			`"nats":[{"name":"n1","natIpAllocateOption":"AUTO_ONLY"},{"name":"n2","natIpAllocateOption":"BOGUS"}]`)
		wantCode(t, c.method+" natIpAllocateOption", st, 400, b)

		if want := "'resource.nats[1].natIpAllocateOption': 'BOGUS'"; !strings.Contains(errMessage(b), want) {
			t.Errorf("%s: message %q, want it to contain %q", c.method, errMessage(b), want)
		}
	}

	st, _ = rawCall(t, ts, "GET", "regions/us-central1/routers/new", "")
	if st != 404 {
		t.Errorf("GET rejected router status = %d, want 404", st)
	}

	for i, fields := range []string{
		`"bgp":{"asn":16550}`, `"bgp":{"asn":64512}`, `"bgp":{"asn":65534}`,
		`"bgp":{"asn":4200000000}`, `"bgp":{"asn":4294967294}`, `"bgp":{"advertiseMode":"DEFAULT"}`,
		`"nats":[{"name":"n1","natIpAllocateOption":"AUTO_ONLY"}]`,
		`"nats":[{"name":"n1","natIpAllocateOption":"MANUAL_ONLY"}]`,
		`"nats":[{"name":"n1","type":"PRIVATE"}]`,
	} {
		st, b := send("POST", "regions/us-central1/routers", "ok"+strconv.Itoa(i), fields)
		wantCode(t, "insert "+fields, st, 200, b)
	}
}
