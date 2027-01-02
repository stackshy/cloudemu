package vpc_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// rawCall sends a JSON request to the emulator's compute API and returns the
// status code and decoded body.
func rawCall(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequest(method, ts.URL+"/compute/v1/projects/"+testProject+"/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	var out map[string]any

	_ = json.Unmarshal(raw, &out)

	return resp.StatusCode, out
}

func errMessage(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	m, _ := e["message"].(string)

	return m
}

func wantCode(t *testing.T, name string, got, want int, body map[string]any) {
	t.Helper()

	if got != want {
		t.Fatalf("%s: status = %d, want %d (%s)", name, got, want, errMessage(body))
	}
}

func TestResourceNameValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed network: %d %v", st, b)
	}

	bad := []string{"BadName", "1abc", "a_b", "-abc", "abc-", strings.Repeat("a", 64), "a.b"}

	targets := []struct{ path, body string }{
		{"global/networks", `{"name":"%s"}`},
		{"regions/us-central1/subnetworks", `{"name":"%s","network":"global/networks/n1","ipCidrRange":"10.9.0.0/24"}`},
		{"global/firewalls", `{"name":"%s","network":"global/networks/n1","allowed":[{"IPProtocol":"tcp"}]}`},
		{"global/routes", `{"name":"%s","network":"global/networks/n1","destRange":"10.0.0.0/8","nextHopGateway":"default-internet-gateway"}`},
		{"regions/us-central1/routers", `{"name":"%s","network":"global/networks/n1"}`},
		{"global/addresses", `{"name":"%s"}`},
	}

	for _, tg := range targets {
		for _, name := range bad {
			st, b := rawCall(t, ts, "POST", tg.path, strings.ReplaceAll(tg.body, "%s", name))
			if st != 400 || !strings.Contains(errMessage(b), "resource.name") {
				t.Errorf("%s name %q: status %d msg %q, want 400 naming resource.name", tg.path, name, st, errMessage(b))
			}
		}
	}

	good := strings.Repeat("a", 63)
	if st, b := rawCall(t, ts, "POST", "global/firewalls",
		`{"name":"`+good+`","network":"global/networks/n1","allowed":[{"IPProtocol":"tcp"}]}`); st != 200 {
		t.Errorf("63-char name rejected: %d %s", st, errMessage(b))
	}
}

func TestNetworkMtuAndModeValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, mtu := range []string{"100", "1299", "8897", "9000"} {
		st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n-bad","mtu":`+mtu+`}`)
		wantCode(t, "mtu "+mtu, st, 400, b)
	}

	for _, mtu := range []string{"1300", "1460", "8896"} {
		st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n-`+mtu+`","autoCreateSubnetworks":false,"mtu":`+mtu+`}`)
		wantCode(t, "mtu "+mtu, st, 200, b)
	}

	st, b := rawCall(t, ts, "PATCH", "global/networks/n-1300", `{"mtu":9000}`)
	wantCode(t, "patch mtu", st, 400, b)

	st, b = rawCall(t, ts, "PATCH", "global/networks/n-1300", `{"routingConfig":{"routingMode":"BOGUS"}}`)
	wantCode(t, "routing mode", st, 400, b)

	// The subnet mode is immutable through PATCH.
	st, b = rawCall(t, ts, "PATCH", "global/networks/n-1300", `{"autoCreateSubnetworks":true}`)
	wantCode(t, "patch autoCreate", st, 400, b)

	st, b = rawCall(t, ts, "PATCH", "global/networks/n-1300", `{"autoCreateSubnetworks":false,"mtu":1500}`)
	wantCode(t, "patch same mode", st, 200, b)
}

func TestNetworkPutMethodNotAllowed(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n-put","autoCreateSubnetworks":false}`)
	wantCode(t, "insert network", st, 200, b)

	st, b = rawCall(t, ts, "PUT", "global/networks/n-put", `{"description":"via-put"}`)
	wantCode(t, "put network", st, 405, b)

	_, got := rawCall(t, ts, "GET", "global/networks/n-put", "")
	if desc, _ := got["description"].(string); desc != "" {
		t.Fatalf("description after rejected PUT = %q, want empty", desc)
	}

	st, b = rawCall(t, ts, "PATCH", "global/networks/n-put", `{"description":"via-patch"}`)
	wantCode(t, "patch network", st, 200, b)

	_, got = rawCall(t, ts, "GET", "global/networks/n-put", "")
	if desc, _ := got["description"].(string); desc != "via-patch" {
		t.Fatalf("description after PATCH = %q, want via-patch", desc)
	}
}

func TestSubnetRangeValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, n := range []string{"n1", "n2"} {
		if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"`+n+`","autoCreateSubnetworks":false}`); st != 200 {
			t.Fatalf("seed %s: %d %v", n, st, b)
		}
	}

	sub := func(name, net, region, cidr string) (int, map[string]any) {
		return rawCall(t, ts, "POST", "regions/"+region+"/subnetworks",
			`{"name":"`+name+`","network":"global/networks/`+net+`","ipCidrRange":"`+cidr+`"}`)
	}

	if st, b := sub("s1", "n1", "us-central1", "10.1.0.0/16"); st != 200 {
		t.Fatalf("seed subnet: %d %s", st, errMessage(b))
	}

	cases := []struct {
		name, net, region, cidr string
		want                    int
	}{
		{"bogus", "n1", "us-central1", "bogus", 400},
		{"unaligned host bits", "n1", "us-central1", "10.2.0.1/24", 400},
		{"inside sibling", "n1", "us-central1", "10.1.5.0/24", 400},
		{"inside sibling other region", "n1", "europe-west1", "10.1.5.0/24", 400},
		{"covers sibling", "n1", "us-central1", "10.0.0.0/8", 400},
		{"same range other network", "n2", "us-central1", "10.1.0.0/16", 200},
		{"disjoint", "n1", "us-central1", "10.2.0.0/24", 200},
	}

	for i, c := range cases {
		st, b := sub("s-"+string(rune('a'+i)), c.net, c.region, c.cidr)
		wantCode(t, c.name, st, c.want, b)

		if c.want == 400 && !strings.Contains(strings.ToLower(errMessage(b)), "ipcidrrange") {
			t.Errorf("%s: message %q", c.name, errMessage(b))
		}
	}

	// Secondary ranges join the overlap check.
	st, b := rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s-sec","network":"global/networks/n1","ipCidrRange":"10.3.0.0/24",`+
			`"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"10.1.9.0/24"}]}`)
	wantCode(t, "secondary inside sibling", st, 400, b)

	st, b = rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s-sec2","network":"global/networks/n1","ipCidrRange":"10.3.0.0/24",`+
			`"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"192.168.0.0/20"}]}`)
	wantCode(t, "disjoint secondary", st, 200, b)

	st, b = rawCall(t, ts, "POST", "regions/us-central1/subnetworks",
		`{"name":"s-sec3","network":"global/networks/n1","ipCidrRange":"10.4.0.0/24",`+
			`"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"192.168.8.0/24"}]}`)
	wantCode(t, "secondary inside other secondary", st, 400, b)

	// expandIpCidrRange may not swallow a sibling either.
	st, b = rawCall(t, ts, "POST", "regions/us-central1/subnetworks/s-g/expandIpCidrRange", `{"ipCidrRange":"10.0.0.0/14"}`)
	wantCode(t, "expand over sibling", st, 400, b)
}

func TestFirewallRuleKindValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed: %d %v", st, b)
	}

	fw := func(name, rules string) (int, map[string]any) {
		return rawCall(t, ts, "POST", "global/firewalls", `{"name":"`+name+`","network":"global/networks/n1"`+rules+`}`)
	}

	st, b := fw("none", "")
	wantCode(t, "neither", st, 400, b)

	st, b = fw("both", `,"allowed":[{"IPProtocol":"tcp"}],"denied":[{"IPProtocol":"udp"}]`)
	wantCode(t, "both", st, 400, b)

	st, b = fw("allow", `,"allowed":[{"IPProtocol":"tcp"}]`)
	wantCode(t, "allowed", st, 200, b)

	st, b = fw("deny", `,"denied":[{"IPProtocol":"udp"}]`)
	wantCode(t, "denied", st, 200, b)

	// A patch that leaves both kinds set is rejected, one that swaps is not.
	st, b = rawCall(t, ts, "PATCH", "global/firewalls/allow", `{"denied":[{"IPProtocol":"udp"}]}`)
	wantCode(t, "patch to both", st, 400, b)

	st, b = rawCall(t, ts, "PUT", "global/firewalls/allow", `{"name":"allow","network":"global/networks/n1"}`)
	wantCode(t, "put neither", st, 400, b)

	// The network reads back as a full self-link.
	st, b = rawCall(t, ts, "GET", "global/firewalls/allow", "")
	wantCode(t, "get", st, 200, b)

	if n, _ := b["network"].(string); !strings.HasPrefix(n, "http") || !strings.HasSuffix(n, "/projects/"+testProject+"/global/networks/n1") {
		t.Errorf("network = %q, want full self-link", n)
	}
}

func TestRouteValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	if st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`); st != 200 {
		t.Fatalf("seed: %d %v", st, b)
	}

	route := func(name, fields string) (int, map[string]any) {
		return rawCall(t, ts, "POST", "global/routes", `{"name":"`+name+`"`+fields+`}`)
	}

	const net = `,"network":"global/networks/n1"`

	cases := []struct {
		name, fields string
		want         int
	}{
		{"no next hop", net + `,"destRange":"10.0.0.0/8"`, 400},
		{"two next hops", net + `,"destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1","nextHopGateway":"default-internet-gateway"`, 400},
		{"bogus destRange", net + `,"destRange":"bogus","nextHopGateway":"default-internet-gateway"`, 400},
		{"missing destRange", net + `,"nextHopGateway":"default-internet-gateway"`, 400},
		{"bad nextHopIp", net + `,"destRange":"10.0.0.0/8","nextHopIp":"nope"`, 400},
		{"priority range", net + `,"destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1","priority":70000`, 400},
		{"missing network", `,"destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1"`, 400},
		{"unknown network", `,"network":"global/networks/ghost","destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1"`, 404},
		{"missing instance", net + `,"destRange":"10.0.0.0/8","nextHopInstance":"projects/` + testProject +
			`/zones/us-central1-a/instances/ghost"`, 404},
		{"valid ip", net + `,"destRange":"10.0.0.0/8","nextHopIp":"10.1.1.1"`, 200},
		{"valid gateway", net + `,"destRange":"0.0.0.0/0","nextHopGateway":"default-internet-gateway"`, 200},
	}

	for i, c := range cases {
		st, b := route("r"+string(rune('a'+i)), c.fields)
		wantCode(t, c.name, st, c.want, b)
	}
}

func TestAddressEnumValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	bad := []string{
		`{"name":"a1","addressType":"SIDEWAYS"}`,
		`{"name":"a2","networkTier":"GOLD"}`,
		`{"name":"a3","purpose":"NOPE"}`,
		`{"name":"a4","ipVersion":"IPV5"}`,
		`{"name":"a5","purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16}`,
		`{"name":"a6","purpose":"VPC_PEERING","addressType":"INTERNAL","network":"global/networks/n1"}`,
	}

	for _, body := range bad {
		if st, b := rawCall(t, ts, "POST", "global/addresses", body); st != 400 {
			t.Errorf("%s: status %d (%s), want 400", body, st, errMessage(b))
		}
	}

	for _, body := range []string{
		`{"name":"ok1","addressType":"EXTERNAL","networkTier":"STANDARD"}`,
		`{"name":"ok2","addressType":"INTERNAL","purpose":"GCE_ENDPOINT"}`,
	} {
		if st, b := rawCall(t, ts, "POST", "regions/us-central1/addresses", body); st != 200 {
			t.Errorf("%s: status %d (%s)", body, st, errMessage(b))
		}
	}
}

// TestAddressIPValidation requires resource.address to be an IP address in
// both scopes, and keeps the IPv4 and IPv6 addresses callers may ask for.
func TestAddressIPValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, path := range []string{"regions/us-central1/addresses", "global/addresses"} {
		for _, ip := range []string{"999.999.999.999", "not-an-ip", "10.0.0.0/24", "1.2.3"} {
			st, b := rawCall(t, ts, "POST", path, `{"name":"bad","address":"`+ip+`"}`)
			if want := "'resource.address': '" + ip + "'"; st != 400 || !strings.Contains(errMessage(b), want) {
				t.Errorf("%s %s: status %d msg %q, want 400 naming %s", path, ip, st, errMessage(b), want)
			}
		}

		st, b := rawCall(t, ts, "GET", path+"/bad", "")
		wantCode(t, "get a rejected address", st, 404, b)

		for name, ip := range map[string]string{"v4": "34.10.20.30", "v6": "2600:1900::1"} {
			st, b := rawCall(t, ts, "POST", path, `{"name":"`+name+`","address":"`+ip+`"}`)
			wantCode(t, path+" "+ip, st, 200, b)

			if _, b = rawCall(t, ts, "GET", path+"/"+name, ""); b["address"] != ip {
				t.Errorf("%s/%s address = %v, want %s", path, name, b["address"], ip)
			}
		}
	}
}

// TestAddressScopeValidation covers the networkTier and purpose values that
// depend on the scope and type of an address.
func TestAddressScopeValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	const (
		regional = "regions/us-central1/addresses"
		global   = "global/addresses"
		peering  = `"purpose":"VPC_PEERING","addressType":"INTERNAL","prefixLength":16,"network":"global/networks/n1"`
	)

	cases := []struct {
		path, fields, badField string
	}{
		{global, `"networkTier":"STANDARD"`, "networkTier"},
		{global, `"addressType":"INTERNAL","networkTier":"STANDARD"`, "networkTier"},
		{regional, `"addressType":"INTERNAL","networkTier":"STANDARD"`, "networkTier"},
		{global, `"addressType":"INTERNAL","purpose":"GCE_ENDPOINT"`, "purpose"},
		{global, `"addressType":"INTERNAL","purpose":"DNS_RESOLVER"`, "purpose"},
		{global, `"purpose":"NAT_AUTO"`, "purpose"},
		{global, `"addressType":"INTERNAL","purpose":"IPSEC_INTERCONNECT","prefixLength":29`, "purpose"},
		{global, `"addressType":"INTERNAL","purpose":"SHARED_LOADBALANCER_VIP"`, "purpose"},
		{regional, peering, "purpose"},
		{regional, `"addressType":"INTERNAL","purpose":"PRIVATE_SERVICE_CONNECT"`, "purpose"},
		{regional, `"purpose":"PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0"`, "purpose"},
		{regional, `"purpose":"PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1"`, "purpose"},

		{global, `"networkTier":"PREMIUM"`, ""},
		{regional, `"networkTier":"STANDARD"`, ""},
		{regional, `"addressType":"INTERNAL","networkTier":"PREMIUM"`, ""},
		{global, peering, ""},
		{global, `"addressType":"INTERNAL","purpose":"PRIVATE_SERVICE_CONNECT"`, ""},
		{global, `"purpose":"PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0"`, ""},
		{regional, `"addressType":"INTERNAL","purpose":"GCE_ENDPOINT"`, ""},
		{regional, `"addressType":"INTERNAL","purpose":"SHARED_LOADBALANCER_VIP"`, ""},
	}

	for i, c := range cases {
		want := 200
		if c.badField != "" {
			want = 400
		}

		st, b := rawCall(t, ts, "POST", c.path, `{"name":"a`+strconv.Itoa(i)+`",`+c.fields+`}`)
		if st != want {
			t.Errorf("%s %s: status %d (%s), want %d", c.path, c.fields, st, errMessage(b), want)
		} else if c.badField != "" && !strings.Contains(errMessage(b), "'resource."+c.badField+"'") {
			t.Errorf("%s %s: msg %q does not name resource.%s", c.path, c.fields, errMessage(b), c.badField)
		}
	}
}

// TestRouteGatewayAndRangeValidation (GCP-609): the only next hop gateway is
// default-internet-gateway, in any of its reference forms, and destRange must
// be a network address.
func TestRouteGatewayAndRangeValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed", st, 200, b)

	insert := func(name, destRange, gateway string) (int, map[string]any) {
		return rawCall(t, ts, "POST", "global/routes", `{"name":"`+name+`","network":"global/networks/n1","destRange":"`+
			destRange+`","nextHopGateway":"`+gateway+`"}`)
	}

	const gw = "default-internet-gateway"

	for _, c := range []struct{ destRange, gateway, want string }{
		{"192.168.30.0/24", "not-a-gateway", "'resource.nextHopGateway': 'not-a-gateway'"},
		{"192.168.30.0/24", "global/gateways/other", "'resource.nextHopGateway': 'global/gateways/other'"},
		{"192.168.30.0/24", "global/networks/" + gw, "'resource.nextHopGateway': 'global/networks/" + gw + "'"},
		{"192.168.30.1/24", gw, "'resource.destRange': '192.168.30.1/24'"},
		{"2001:db8::1/32", gw, "'resource.destRange': '2001:db8::1/32'"},
	} {
		st, b := insert("bad", c.destRange, c.gateway)
		wantCode(t, c.destRange+" via "+c.gateway, st, 400, b)

		if !strings.Contains(errMessage(b), c.want) {
			t.Errorf("message %q, want it to contain %q", errMessage(b), c.want)
		}
	}

	for i, gateway := range []string{
		gw, "global/gateways/" + gw, "projects/" + testProject + "/global/gateways/" + gw,
		"https://www.googleapis.com/compute/v1/projects/" + testProject + "/global/gateways/" + gw,
	} {
		st, b := insert("ok"+strconv.Itoa(i), "192.168.30.0/24", gateway)
		wantCode(t, "gateway "+gateway, st, 200, b)
	}

	st, b = insert("ok-v6", "2001:db8::/32", gw)
	wantCode(t, "IPv6 range", st, 200, b)
}

// TestSubnetEnumValidation (GCP-110): a subnetwork takes only the documented
// purpose and stackType values.
func TestSubnetEnumValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"se-n","autoCreateSubnetworks":false}`)
	wantCode(t, "seed", st, 200, b)

	const subnets = "regions/us-central1/subnetworks"

	insert := func(name string, third int, field, value string) (int, map[string]any) {
		return rawCall(t, ts, "POST", subnets, `{"name":"`+name+`","network":"global/networks/se-n","ipCidrRange":"10.26.`+
			strconv.Itoa(third)+`.0/24","`+field+`":"`+value+`"}`)
	}

	reject := func(what, field string, st int, b map[string]any) {
		t.Helper()
		wantCode(t, what+" "+field, st, 400, b)

		if want := "'resource." + field + "': 'BOGUS'"; !strings.Contains(errMessage(b), want) {
			t.Errorf("%s: message %q, want it to contain %q", what, errMessage(b), want)
		}
	}

	third := 0

	for field, values := range map[string][]string{
		"purpose": {
			"PRIVATE", "PRIVATE_RFC_1918", "PRIVATE_NAT", "PRIVATE_SERVICE_CONNECT", "PEER_MIGRATION",
			"REGIONAL_MANAGED_PROXY", "GLOBAL_MANAGED_PROXY", "INTERNAL_HTTPS_LOAD_BALANCER",
		},
		"stackType": {"IPV4_ONLY", "IPV4_IPV6", "IPV6_ONLY"},
	} {
		st, b := insert("bad", third, field, "BOGUS")
		reject("insert", field, st, b)

		for _, v := range values {
			name := "ok" + strconv.Itoa(third)

			st, b := insert(name, third, field, v)
			wantCode(t, field+" "+v, st, 200, b)

			if _, got := rawCall(t, ts, "GET", subnets+"/"+name, ""); got[field] != v {
				t.Errorf("%s = %v, want %s", field, got[field], v)
			}

			third++
		}
	}

	_, got := rawCall(t, ts, "GET", subnets+"/ok0", "")
	fingerprint, _ := got["fingerprint"].(string)

	for _, field := range []string{"purpose", "stackType"} {
		st, b := rawCall(t, ts, "PATCH", subnets+"/ok0", `{"fingerprint":"`+fingerprint+`","`+field+`":"BOGUS"}`)
		reject("patch", field, st, b)
	}
}

// TestSubnetPrefixLength (GCP-111): an IPv4 range of a subnetwork has a mask
// between /4 and /29, whether it is the primary range, a secondary range or the
// range of an expansion. Only a secondary range may be IPv6, with a /64 mask.
func TestSubnetPrefixLength(t *testing.T) {
	ts := newGCPNetServer(t)

	const (
		subnets  = "regions/us-central1/subnetworks"
		network  = `"network":"global/networks/n1"`
		primary  = "'resource.ipCidrRange': "
		pods     = "'resource.secondaryIpRanges[1].ipCidrRange': "
		maskHint = "/4 to /29"
		ipv6Hint = "IPv6 range with a /64 mask"
	)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	reject := func(method, path, body, want string) {
		t.Helper()

		st, b := rawCall(t, ts, method, path, body)
		if msg := errMessage(b); st != 400 || !strings.Contains(msg, want) || !strings.Contains(msg, maskHint) {
			t.Errorf("%s %s: status %d message %q, want 400 with %s and %s", method, body, st, msg, want, maskHint)
		}
	}

	secondary := func(cidr string) string {
		return `"secondaryIpRanges":[{"rangeName":"ok","ipCidrRange":"10.60.0.0/29"},{"rangeName":"pods","ipCidrRange":"` + cidr + `"}]`
	}

	for _, cidr := range []string{"10.29.0.0/32", "10.29.0.0/31", "10.29.0.0/30", "0.0.0.0/3", "fd20::/63", "fd20::/65", "fd20::/29"} {
		reject("POST", subnets, `{"name":"bad",`+network+`,"ipCidrRange":"`+cidr+`"}`, primary+"'"+cidr+"'")

		body := `{"name":"bad",` + network + `,"ipCidrRange":"10.40.0.0/24",` + secondary(cidr) + `}`
		reject("POST", subnets, body, pods+"'"+cidr+"'")
		reject("POST", subnets, body, ipv6Hint)
	}

	// The primary range is IPv4 only, a secondary range is not.
	reject("POST", subnets, `{"name":"bad",`+network+`,"ipCidrRange":"fd20::/64"}`, primary+"'fd20::/64'")

	st, b = rawCall(t, ts, "GET", subnets+"/bad", "")
	wantCode(t, "get a rejected subnetwork", st, 404, b)

	st, b = rawCall(t, ts, "POST", subnets, `{"name":"small",`+network+`,"ipCidrRange":"10.29.0.0/29",`+secondary("10.61.0.0/29")+`}`)
	wantCode(t, "insert /29", st, 200, b)

	st, b = rawCall(t, ts, "POST", "global/networks", `{"name":"n2","autoCreateSubnetworks":false}`)
	wantCode(t, "second network", st, 200, b)

	st, b = rawCall(t, ts, "POST", subnets, `{"name":"big","network":"global/networks/n2","ipCidrRange":"240.0.0.0/4"}`)
	wantCode(t, "insert /4", st, 200, b)

	_, got := rawCall(t, ts, "GET", subnets+"/small", "")
	fingerprint, _ := got["fingerprint"].(string)

	reject("PATCH", subnets+"/small", `{"fingerprint":"`+fingerprint+`",`+secondary("10.62.0.0/30")+`}`, pods+"'10.62.0.0/30'")
	reject("POST", subnets+"/small/expandIpCidrRange", `{"ipCidrRange":"0.0.0.0/3"}`, "'ipCidrRange': '0.0.0.0/3'")

	st, b = rawCall(t, ts, "POST", subnets+"/small/expandIpCidrRange", `{"ipCidrRange":"10.29.0.0/28"}`)
	wantCode(t, "expand to /28", st, 200, b)

	st, b = rawCall(t, ts, "POST", subnets, `{"name":"v6",`+network+`,"ipCidrRange":"10.41.0.0/24",`+
		`"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"fd20::/64"}]}`)
	wantCode(t, "insert with an IPv6 /64 secondary range", st, 200, b)

	_, got = rawCall(t, ts, "GET", subnets+"/v6", "")
	if ranges, _ := got["secondaryIpRanges"].([]any); len(ranges) != 1 || ranges[0].(map[string]any)["ipCidrRange"] != "fd20::/64" {
		t.Errorf("secondaryIpRanges = %v, want fd20::/64", got["secondaryIpRanges"])
	}

	fingerprint, _ = got["fingerprint"].(string)
	patch := func(cidr string) string {
		return `{"fingerprint":"` + fingerprint + `","secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"` + cidr + `"}]}`
	}

	st, b = rawCall(t, ts, "PATCH", subnets+"/v6", patch("fd20:0:0:2::/63"))
	wantCode(t, "patch to an IPv6 /63 secondary range", st, 400, b)

	st, b = rawCall(t, ts, "PATCH", subnets+"/v6", patch("fd20:0:0:1::/64"))
	wantCode(t, "patch to an IPv6 /64 secondary range", st, 200, b)

	st, b = rawCall(t, ts, "POST", subnets, `{"name":"v6-dup",`+network+`,"ipCidrRange":"10.42.0.0/24",`+
		`"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"fd20:0:0:1::/64"}]}`)
	wantCode(t, "insert with a taken IPv6 secondary range", st, 400, b)
}

// TestSubnetRoleNeedsProxyPurpose (GCP-122): a subnetwork without a purpose is
// PRIVATE, so it takes a role no more than one inserted as PRIVATE does.
func TestSubnetRoleNeedsProxyPurpose(t *testing.T) {
	ts := newGCPNetServer(t)

	const subnets = "regions/us-central1/subnetworks"

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	insert := func(name, third, fields string) (int, map[string]any) {
		return rawCall(t, ts, "POST", subnets,
			`{"name":"`+name+`","network":"global/networks/n1","ipCidrRange":"10.7.`+third+`.0/24"`+fields+`}`)
	}

	setRole := func(name, role string) (int, map[string]any) {
		t.Helper()

		_, got := rawCall(t, ts, "GET", subnets+"/"+name, "")
		fingerprint, _ := got["fingerprint"].(string)

		return rawCall(t, ts, "PATCH", subnets+"/"+name, `{"fingerprint":"`+fingerprint+`","role":"`+role+`"}`)
	}

	wantRoleError := func(what string, st int, b map[string]any) {
		t.Helper()
		wantCode(t, what, st, 400, b)

		if !strings.Contains(errMessage(b), "'resource.role': 'ACTIVE'") {
			t.Errorf("%s: message %q does not name resource.role", what, errMessage(b))
		}
	}

	st, b = insert("bad", "0", `,"role":"ACTIVE"`)
	wantRoleError("insert a role without a purpose", st, b)

	for third, c := range []struct{ name, fields string }{
		{"unset", ""}, {"private", `,"purpose":"PRIVATE"`},
	} {
		st, b = insert(c.name, strconv.Itoa(third), c.fields)
		wantCode(t, "insert "+c.name, st, 200, b)

		st, b = setRole(c.name, "ACTIVE")
		wantRoleError("patch "+c.name, st, b)
	}

	st, b = insert("proxy", "9", `,"purpose":"REGIONAL_MANAGED_PROXY","role":"ACTIVE"`)
	wantCode(t, "insert proxy", st, 200, b)

	st, b = setRole("proxy", "BACKUP")
	wantCode(t, "patch proxy", st, 200, b)

	if _, b = rawCall(t, ts, "GET", subnets+"/proxy", ""); b["role"] != "BACKUP" {
		t.Errorf("proxy role = %v, want BACKUP", b["role"])
	}
}

// TestNetworkFirewallPolicyOrderInsertValidation (GCP-106): networks.insert
// takes the two documented enforcement orders and nothing else.
func TestNetworkFirewallPolicyOrderInsertValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	const field = "networkFirewallPolicyEnforcementOrder"

	insert := func(name, order string) (int, map[string]any) {
		return rawCall(t, ts, "POST", "global/networks",
			`{"name":"`+name+`","autoCreateSubnetworks":false,"`+field+`":"`+order+`"}`)
	}

	st, b := insert("bad", "BOGUS")
	wantCode(t, "unknown order", st, 400, b)

	if want := "'resource." + field + "': 'BOGUS'"; !strings.Contains(errMessage(b), want) {
		t.Errorf("message %q does not contain %q", errMessage(b), want)
	}

	st, b = rawCall(t, ts, "GET", "global/networks/bad", "")
	wantCode(t, "get a rejected network", st, 404, b)

	for name, order := range map[string]string{"before": "BEFORE_CLASSIC_FIREWALL", "after": "AFTER_CLASSIC_FIREWALL"} {
		st, b = insert(name, order)
		wantCode(t, order, st, 200, b)

		if _, b = rawCall(t, ts, "GET", "global/networks/"+name, ""); b[field] != order {
			t.Errorf("%s = %v, want %s", field, b[field], order)
		}
	}
}
