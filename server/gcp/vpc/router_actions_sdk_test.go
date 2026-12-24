package vpc_test

import (
	"context"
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
