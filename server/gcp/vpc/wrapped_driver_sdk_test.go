package vpc_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestWrappedDriverKeepsGCPCollections runs the handler on a provider with the
// chaos engine in its chain: routers, routes, addresses, peerings, subnetwork
// patches and the GCP-only collections must still reach the provider through
// the chain, and must take its faults.
func TestWrappedDriverKeepsGCPCollections(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithInterceptors(engine))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: cloudP.VPC, Compute: cloudP.GCE, Operations: cloudP.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	insertNet(t, ctx, newNetClient(t, ts.URL, ts.Client()), "n1")

	steps := []struct{ name, method, path, body string }{
		{"router", "POST", "regions/us-central1/routers", `{"name":"rt","network":"global/networks/n1"}`},
		{"route", "POST", "global/routes",
			`{"name":"r1","network":"global/networks/n1","destRange":"10.9.0.0/24","nextHopGateway":"global/gateways/default-internet-gateway"}`},
		{"address", "POST", "regions/us-central1/addresses", `{"name":"a1"}`},
		{"router get", "GET", "regions/us-central1/routers/rt", ""},
		{"route get", "GET", "global/routes/r1", ""},
		{"subnet", "POST", "regions/us-central1/subnetworks", `{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.1.0.0/24"}`},
		{"subnet patch", "PATCH", "regions/us-central1/subnetworks/s1", `{"description":"d","fingerprint":"%s"}`},
		{"network 2", "POST", "global/networks", `{"name":"n2","autoCreateSubnetworks":false}`},
		{"peering", "POST", "global/networks/n1/addPeering", `{"networkPeering":{"name":"p","network":"global/networks/n2"}}`},
		{"peering range", "POST", "global/addresses",
			`{"name":"psa","purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16,"network":"global/networks/n1"}`},
	}

	for _, s := range steps {
		if s.name == "subnet patch" {
			_, cur := rawCall(t, ts, "GET", s.path, "")
			s.body = fmt.Sprintf(s.body, cur["fingerprint"])
		}

		st, b := rawCall(t, ts, s.method, s.path, s.body)
		wantCode(t, s.name, st, 200, b)
	}

	gws, err := compute.NewVpnGatewaysRESTClient(ctx, netClientOpts(ts)...)
	if err != nil {
		t.Fatal(err)
	}

	insertGateway := func(name string) (*compute.Operation, error) {
		return gws.Insert(ctx, &computepb.InsertVpnGatewayRequest{
			Project: testProject, Region: testRegion,
			VpnGatewayResource: &computepb.VpnGateway{Name: proto.String(name), Network: proto.String("global/networks/n1")},
		})
	}

	op, err := insertGateway("gw")
	mustDo(t, "gateway through the chain", op, err)

	outage := engine.Apply(chaos.ServiceOutage("networking", time.Hour))

	if _, err = insertGateway("gw2"); err == nil {
		t.Fatal("gateway insert succeeded during a networking outage")
	}

	outage.Stop()

	op, err = insertGateway("gw2")
	mustDo(t, "gateway after the outage", op, err)
}
