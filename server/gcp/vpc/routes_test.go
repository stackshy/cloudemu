package vpc_test

import (
	"context"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"
)

// TestSDKRouteRoundTrip covers the compute-networking finding that the Routes
// API was entirely unrouted (501). Insert/Get/List/Delete must now work.
func TestSDKRouteRoundTrip(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "default")

	client, err := gcpcompute.NewRoutesRESTClient(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewRoutesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	insertOp, err := client.Insert(ctx, &computepb.InsertRouteRequest{
		Project: testProject,
		RouteResource: &computepb.Route{
			Name:           ptrStr("route-1"),
			Network:        ptrStr("projects/" + testProject + "/global/networks/default"),
			DestRange:      ptrStr("0.0.0.0/0"),
			NextHopGateway: ptrStr("projects/" + testProject + "/global/gateways/default-internet-gateway"),
			Priority:       func() *uint32 { p := uint32(1000); return &p }(),
		},
	})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := insertOp.Wait(ctx); err != nil {
		t.Fatalf("Insert wait: %v", err)
	}

	got, err := client.Get(ctx, &computepb.GetRouteRequest{Project: testProject, Route: "route-1"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.GetName() != "route-1" {
		t.Errorf("name=%s want route-1", got.GetName())
	}

	if got.GetDestRange() != "0.0.0.0/0" {
		t.Errorf("destRange=%s want 0.0.0.0/0", got.GetDestRange())
	}

	if got.GetKind() != "compute#route" || got.GetSelfLink() == "" {
		t.Errorf("kind=%s selfLink=%s want populated", got.GetKind(), got.GetSelfLink())
	}

	if got.GetCreationTimestamp() == "" {
		t.Error("creationTimestamp empty, want RFC3339")
	}

	it := client.List(ctx, &computepb.ListRoutesRequest{Project: testProject})

	found := false

	for {
		rt, iterErr := it.Next()
		if iterErr != nil {
			break
		}

		if rt.GetName() == "route-1" {
			found = true
		}
	}

	if !found {
		t.Error("List did not return route-1")
	}

	delOp, err := client.Delete(ctx, &computepb.DeleteRouteRequest{Project: testProject, Route: "route-1"})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := delOp.Wait(ctx); err != nil {
		t.Errorf("Delete wait: %v", err)
	}

	if _, err := client.Get(ctx, &computepb.GetRouteRequest{Project: testProject, Route: "route-1"}); err == nil {
		t.Error("Get after Delete: want error, got nil")
	}
}

// TestRouteDefaults (GCP-113): a route reads back priority 1000 when the insert
// omits it, keeps an explicit 0, and is always STATIC.
func TestRouteDefaults(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "rd-n")

	for name, c := range map[string]struct {
		route computev1.Route
		want  int64
	}{
		"omitted":  {computev1.Route{}, 1000},
		"zero":     {computev1.Route{ForceSendFields: []string{"Priority"}}, 0},
		"explicit": {computev1.Route{Priority: 200, RouteType: "BGP"}, 200},
	} {
		rt := c.route
		rt.Name, rt.Network, rt.DestRange, rt.NextHopIp = name, "global/networks/rd-n", "192.168.20.0/24", "10.0.0.2"

		if _, err := svc.Routes.Insert(testProject, &rt).Context(ctx).Do(); err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}

		got, err := svc.Routes.Get(testProject, name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}

		if got.Priority != c.want || got.RouteType != "STATIC" {
			t.Errorf("%s: priority=%d routeType=%q, want %d and STATIC", name, got.Priority, got.RouteType, c.want)
		}
	}
}
