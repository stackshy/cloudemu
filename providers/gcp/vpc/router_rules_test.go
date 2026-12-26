package vpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const noNetwork = "Required field 'resource.network' not specified"

// wantMissingNetwork checks that err reports the missing network as a required
// field, which is a different wire reason than an invalid one.
func wantMissingNetwork(t *testing.T, err error) {
	t.Helper()
	wantRefusal(t, err, noNetwork)

	var missing *driver.GCPRequiredFieldError
	if !errors.As(err, &missing) || missing.Field != "resource.network" {
		t.Errorf("err = %#v, want GCPRequiredFieldError for resource.network", err)
	}
}

func TestGCPRouterInsertRules(t *testing.T) {
	const (
		badASN = "Invalid value for field 'resource.bgp.asn': '1'. Must be a private ASN (64512-65534 or 4200000000-4294967294) or 16550."
		badNAT = "Invalid value for field 'resource.nats[1].natIpAllocateOption': 'SOME'. Must be AUTO_ONLY or MANUAL_ONLY."
	)

	for name, tc := range map[string]struct{ router, body, want string }{
		"valid":      {"r", `{"network":"n","bgp":{"asn":16550},"nats":[{"natIpAllocateOption":"AUTO_ONLY"}]}`, ""},
		"32 bit asn": {"r", `{"network":"n","bgp":{"asn":4200000000}}`, ""},
		"malformed":  {"", `{"nats":5}`, "malformed body"},
		"name first": {"", `{"bgp":{"asn":1}}`, "name required"},
		"asn":        {"r", `{"bgp":{"asn":1},"nats":[{"natIpAllocateOption":"SOME"}]}`, badASN},
		"nat":        {"r", `{"nats":[{},{"natIpAllocateOption":"SOME"}]}`, badNAT},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, newTestMock().CheckGCPRouterInsert(context.Background(), tc.router, json.RawMessage(tc.body)), tc.want)
		})
	}

	for _, body := range []string{`{}`, `{"network":""}`, `{"network":5}`} {
		wantMissingNetwork(t, newTestMock().CheckGCPRouterInsert(context.Background(), "r", json.RawMessage(body)))
	}
}

func TestGCPRouterChangeRules(t *testing.T) {
	const prior = `{"network":"https://h/compute/v1/projects/p/global/networks/n1"}`

	check := func(body, next string) error {
		return newTestMock().CheckGCPRouterChange(context.Background(), "p",
			json.RawMessage(prior), json.RawMessage(body), json.RawMessage(next))
	}

	// A patch body needs no network of its own; the merged router does.
	wantRefusal(t, check(`{"nats":[]}`, `{"network":"global/networks/n1"}`), "")
	wantMissingNetwork(t, check(`{}`, `{}`))
	wantRefusal(t, check(`{"nats":[{"natIpAllocateOption":"SOME"}]}`, `{}`),
		"Invalid value for field 'resource.nats[0].natIpAllocateOption': 'SOME'. Must be AUTO_ONLY or MANUAL_ONLY.")

	for _, other := range []string{"global/networks/n2", "projects/q/global/networks/n1"} {
		wantRefusal(t, check(`{}`, `{"network":"`+other+`"}`),
			"Invalid value for field 'resource.network': '"+other+"'. The network of a router cannot be changed.")
	}
}

func TestGCPRouteInsertRules(t *testing.T) {
	const (
		hop     = `"network":"n","destRange":"10.0.0.0/8",`
		oneHop  = "Exactly one of nextHopInstance, nextHopIp, nextHopVpnTunnel, nextHopGateway or nextHopIlb must be specified."
		badDest = "Must be an IPv4 or IPv6 CIDR range that starts at its network address."
	)

	for name, tc := range map[string]struct {
		route, body  string
		wantPriority int
		want         string
	}{
		"default priority": {"r", `{` + hop + `"nextHopIp":"10.0.0.1"}`, 1000, ""},
		"null priority":    {"r", `{` + hop + `"nextHopIp":"10.0.0.1","priority":null}`, 1000, ""},
		"priority kept":    {"r", `{` + hop + `"nextHopIp":"10.0.0.1","priority":0}`, 0, ""},
		"gateway url": {"r", `{` + hop + `"nextHopGateway":"https://h/compute/v1/projects/p/global/gateways/default-internet-gateway"}`,
			1000, ""},
		"name first": {"", `{"destRange":5}`, 0, "name required"},
		"malformed":  {"r", `{"destRange":5}`, 0, "malformed route body"},
		"host bits":  {"r", `{"destRange":"10.0.0.1/8"}`, 0, "Invalid value for field 'resource.destRange': '10.0.0.1/8'. " + badDest},
		"priority": {"r", `{` + hop + `"priority":65536}`, 0,
			"Invalid value for field 'resource.priority': '65536'. Must be between 0 and 65535."},
		"no hop":   {"r", `{"destRange":"::/0"}`, 0, oneHop},
		"two hops": {"r", `{` + hop + `"nextHopIp":"10.0.0.1","nextHopIlb":"x"}`, 0, oneHop},
		"hop ip":   {"r", `{` + hop + `"nextHopIp":"x"}`, 0, "Invalid value for field 'resource.nextHopIp': 'x'. Invalid IP address."},
		"gateway": {"r", `{` + hop + `"nextHopGateway":"global/gateways/mine"}`, 0,
			"Invalid value for field 'resource.nextHopGateway': 'global/gateways/mine'. The only supported gateway is default-internet-gateway."},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newTestMock().CheckGCPRouteInsert(context.Background(), tc.route, json.RawMessage(tc.body))
			wantRefusal(t, err, tc.want)

			if got != tc.wantPriority {
				t.Errorf("priority = %d, want %d", got, tc.wantPriority)
			}
		})
	}

	_, err := newTestMock().CheckGCPRouteInsert(context.Background(), "r", json.RawMessage(`{"destRange":"10.0.0.0/8","nextHopIp":"10.0.0.1"}`))
	wantMissingNetwork(t, err)
}
