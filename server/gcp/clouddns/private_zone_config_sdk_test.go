package clouddns_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	netA = "https://www.googleapis.com/compute/v1/projects/demo/global/networks/net-a"
	netB = "https://www.googleapis.com/compute/v1/projects/demo/global/networks/net-b"
)

func privateVis(nets ...string) *dns.ManagedZonePrivateVisibilityConfig {
	cfg := &dns.ManagedZonePrivateVisibilityConfig{}
	for _, n := range nets {
		cfg.Networks = append(cfg.Networks, &dns.ManagedZonePrivateVisibilityConfigNetwork{NetworkUrl: n})
	}

	return cfg
}

func requireBadRequest(t *testing.T, err error) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %v", err)
	}
}

func fwdTargets(addrs ...string) *dns.ManagedZoneForwardingConfig {
	cfg := &dns.ManagedZoneForwardingConfig{}
	for _, a := range addrs {
		cfg.TargetNameServers = append(cfg.TargetNameServers, &dns.ManagedZoneForwardingConfigNameServerTarget{Ipv4Address: a})
	}

	return cfg
}

func TestSDKPrivateZoneForwardingPeeringLogging(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	fwdCfg := fwdTargets("10.1.1.1", "10.1.1.2")
	fwdCfg.TargetNameServers[0].ForwardingPath = "private"

	_, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name: "fwd", DnsName: "fwd.internal.", Visibility: "private",
		PrivateVisibilityConfig: privateVis(netA),
		ForwardingConfig:        fwdCfg,
		CloudLoggingConfig:      &dns.ManagedZoneCloudLoggingConfig{EnableLogging: true},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create fwd: %v", err)
	}

	_, err = svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name: "peer", DnsName: "peer.internal.", Visibility: "private",
		PrivateVisibilityConfig: privateVis(netA),
		PeeringConfig:           &dns.ManagedZonePeeringConfig{TargetNetwork: &dns.ManagedZonePeeringConfigTargetNetwork{NetworkUrl: netB}},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create peer: %v", err)
	}

	got, err := svc.ManagedZones.Get(testProject, "fwd").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get fwd: %v", err)
	}

	fc := got.ForwardingConfig
	if fc == nil || len(fc.TargetNameServers) != 2 || fc.TargetNameServers[0].Ipv4Address != "10.1.1.1" ||
		fc.TargetNameServers[0].ForwardingPath != "private" || fc.Kind != "dns#managedZoneForwardingConfig" {
		t.Fatalf("forwardingConfig not round-tripped: %+v", fc)
	}

	if got.CloudLoggingConfig == nil || !got.CloudLoggingConfig.EnableLogging {
		t.Fatalf("cloudLoggingConfig dropped: %+v", got.CloudLoggingConfig)
	}

	if got.PeeringConfig != nil {
		t.Fatalf("unexpected peeringConfig on fwd zone: %+v", got.PeeringConfig)
	}

	peer, err := svc.ManagedZones.Get(testProject, "peer").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}

	if peer.PeeringConfig == nil || peer.PeeringConfig.TargetNetwork == nil || peer.PeeringConfig.TargetNetwork.NetworkUrl != netB {
		t.Fatalf("peeringConfig dropped: %+v", peer.PeeringConfig)
	}

	if peer.PeeringConfig.TargetNetwork.DeactivateTime != "" {
		t.Fatalf("deactivateTime must be unset, got %q", peer.PeeringConfig.TargetNetwork.DeactivateTime)
	}

	if peer.CloudLoggingConfig == nil || peer.CloudLoggingConfig.EnableLogging {
		t.Fatalf("peer zone logging should be present and off: %+v", peer.CloudLoggingConfig)
	}

	// In-place PATCH of the forwarding targets and logging flag.
	if _, err = svc.ManagedZones.Patch(testProject, "fwd", &dns.ManagedZone{
		ForwardingConfig:   fwdTargets("10.9.9.9"),
		CloudLoggingConfig: &dns.ManagedZoneCloudLoggingConfig{ForceSendFields: []string{"EnableLogging"}},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	got, err = svc.ManagedZones.Get(testProject, "fwd").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get after patch: %v", err)
	}

	if n := got.ForwardingConfig.TargetNameServers; len(n) != 1 || n[0].Ipv4Address != "10.9.9.9" {
		t.Fatalf("forwarding not patched: %+v", n)
	}

	if got.CloudLoggingConfig.EnableLogging {
		t.Fatal("logging should be disabled by patch")
	}

	// A patch that omits the configs leaves them untouched.
	if _, err = svc.ManagedZones.Patch(testProject, "fwd", &dns.ManagedZone{Description: "d"}).Context(ctx).Do(); err != nil {
		t.Fatalf("patch desc: %v", err)
	}

	got, err = svc.ManagedZones.Get(testProject, "fwd").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get after desc patch: %v", err)
	}

	if got.ForwardingConfig == nil || len(got.ForwardingConfig.TargetNameServers) != 1 {
		t.Fatalf("forwarding lost across unrelated patch: %+v", got.ForwardingConfig)
	}
}

func TestSDKPrivateZoneConfigValidation(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	fwd := fwdTargets("10.0.0.1")
	peer := &dns.ManagedZonePeeringConfig{TargetNetwork: &dns.ManagedZonePeeringConfigTargetNetwork{NetworkUrl: netB}}

	badPath := fwdTargets("10.0.0.1")
	badPath.TargetNameServers[0].ForwardingPath = "x"

	cases := map[string]*dns.ManagedZone{
		"forwarding on public": {Name: "v1", DnsName: "v1.example.com.", ForwardingConfig: fwd},
		"peering on public":    {Name: "v2", DnsName: "v2.example.com.", PeeringConfig: peer},
		"both": {
			Name: "v3", DnsName: "v3.internal.", Visibility: "private", PrivateVisibilityConfig: privateVis(netA),
			ForwardingConfig: fwd, PeeringConfig: peer,
		},
		"bad ip": {
			Name: "v4", DnsName: "v4.internal.", Visibility: "private", PrivateVisibilityConfig: privateVis(netA),
			ForwardingConfig: fwdTargets("nope"),
		},
		"bad path": {
			Name: "v5", DnsName: "v5.internal.", Visibility: "private", PrivateVisibilityConfig: privateVis(netA),
			ForwardingConfig: badPath,
		},
	}

	for name, z := range cases {
		_, err := svc.ManagedZones.Create(testProject, z).Context(ctx).Do()
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}

		requireBadRequest(t, err)
	}

	// Patch adding peering to a zone that already forwards is rejected.
	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name: "ok", DnsName: "ok.internal.", Visibility: "private", PrivateVisibilityConfig: privateVis(netA), ForwardingConfig: fwd,
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create ok: %v", err)
	}

	_, err := svc.ManagedZones.Patch(testProject, "ok", &dns.ManagedZone{PeeringConfig: peer}).Context(ctx).Do()
	requireBadRequest(t, err)
}

// Terraform's update sends the zone back with "id" as a JSON number; the patch
// must accept it rather than 400 on decode.
func TestPatchAcceptsNumericZoneID(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudDNS: cloud.CloudDNS}))

	t.Cleanup(ts.Close)

	base := ts.URL + "/dns/v1/projects/" + testProject + "/managedZones"

	do := func(method, url, body string) int {
		req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		defer resp.Body.Close()

		return resp.StatusCode
	}

	if c := do(http.MethodPost, base, `{"name":"z1","dnsName":"z1.example.com."}`); c != http.StatusOK {
		t.Fatalf("create: %d", c)
	}

	if c := do(http.MethodPatch, base+"/z1", `{"id":1234567890,"name":"z1","description":"x"}`); c != http.StatusOK {
		t.Fatalf("patch with numeric id: %d", c)
	}
}
