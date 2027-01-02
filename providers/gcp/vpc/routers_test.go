package vpc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestPutRouterAndRouteRules: the write of a router or route checks its fields,
// and a route gets its priority and routeType.
func TestPutRouterAndRouteRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	v, err := m.CreateVPC(scope.WithProject(ctx, "p"), driver.VPCConfig{CIDRBlock: "10.0.0.0/8", Tags: map[string]string{NetworkNameTag: "n1"}})
	requireNoError(t, err)
	require.NotEmpty(t, v.ID)

	router := driver.GCPNetKey{Collection: driver.GCPColRouters, Project: "p", Scope: "us-central1", Name: "r"}
	putRouter := func(body string) error { return m.PutGCPNetResource(ctx, router, json.RawMessage(body)) }

	wantRefusal(t, putRouter(`{"network":"global/networks/none"}`), "network global/networks/none not found")
	wantRefusal(t, putRouter(`{"network":"projects/other/global/networks/n1"}`), "not found")

	_, err = m.GetGCPNetResource(ctx, router)
	require.Error(t, err, "a refused router is not stored")

	wantRefusal(t, putRouter(`{"network":"global/networks/n1","bgp":{"asn":1}}`), "resource.bgp.asn")
	wantRefusal(t, putRouter(`{"network":"global/networks/n1","nats":[{"natIpAllocateOption":"SOME"}]}`), "natIpAllocateOption")
	requireNoError(t, putRouter(`{"network":"global/networks/n1","bgp":{"asn":64512}}`))
	wantRefusal(t, putRouter(`{"network":"global/networks/n2"}`), "The network of a router cannot be changed.")
	wantRefusal(t, putRouter(`{}`), "'resource.network' not specified")

	route := driver.GCPNetKey{Collection: driver.GCPColRoutes, Project: "p", Scope: driver.GCPScopeGlobal, Name: "rt"}
	putRoute := func(body string) error { return m.PutGCPNetResource(ctx, route, json.RawMessage(body)) }

	const base = `"network":"global/networks/n1",`

	wantRefusal(t, putRoute(`{`+base+`"destRange":"192.168.30.1/24","nextHopIp":"10.0.0.1"}`), "resource.destRange")
	wantRefusal(t, putRoute(`{`+base+`"destRange":"0.0.0.0/0","nextHopGateway":"global/gateways/mine"}`), "resource.nextHopGateway")
	requireNoError(t, putRoute(`{`+base+`"destRange":"0.0.0.0/0","nextHopGateway":"global/gateways/default-internet-gateway"}`))

	got, err := m.GetGCPNetResource(ctx, route)
	requireNoError(t, err)

	if s := string(got.Body); !strings.Contains(s, `"priority":1000`) || !strings.Contains(s, `"routeType":"STATIC"`) {
		t.Errorf("route = %s, want the default priority and routeType", s)
	}
}
