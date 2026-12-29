package clouddns_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func wantAPIError(t *testing.T, err error, code int, reason string) {
	t.Helper()

	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code != code || len(ge.Errors) == 0 || ge.Errors[0].Reason != reason {
		t.Fatalf("want %d %s, got %v", code, reason, err)
	}
}

func mustZone(t *testing.T, svc *dns.Service, z *dns.ManagedZone) {
	t.Helper()

	if _, err := svc.ManagedZones.Create(testProject, z).Do(); err != nil {
		t.Fatalf("create zone %s: %v", z.Name, err)
	}
}

func TestSDKRoutingPolicyRecordSet(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()
	mustZone(t, svc, &dns.ManagedZone{Name: "z", DnsName: "ex.com.", Description: "d"})

	wrr := &dns.ResourceRecordSet{Name: "w.ex.com.", Type: "A", Ttl: 300, RoutingPolicy: &dns.RRSetRoutingPolicy{
		Wrr: &dns.RRSetRoutingPolicyWrrPolicy{Items: []*dns.RRSetRoutingPolicyWrrPolicyWrrPolicyItem{
			// gcloud sends an empty healthCheckedTargets beside static rrdatas.
			{Weight: 0.8, Rrdatas: []string{"1.1.1.1"}, HealthCheckedTargets: &dns.RRSetRoutingPolicyHealthCheckTargets{}},
			{Weight: 0.2, Rrdatas: []string{"2.2.2.2"}},
		}},
	}}
	if _, err := svc.Changes.Create(testProject, "z", &dns.Change{Additions: []*dns.ResourceRecordSet{wrr}}).Do(); err != nil {
		t.Fatalf("add: %v", err)
	}

	got, err := svc.ResourceRecordSets.Get(testProject, "z", "w.ex.com.", "A").Context(ctx).Do()
	if err != nil || got.RoutingPolicy == nil || len(got.RoutingPolicy.Wrr.Items) != 2 || got.RoutingPolicy.Wrr.Items[0].Weight != 0.8 {
		t.Fatalf("get: %v %+v", err, got)
	}

	changes, err := svc.Changes.List(testProject, "z").Do()
	if err != nil || len(changes.Changes) != 2 || changes.Changes[1].Additions[0].RoutingPolicy == nil {
		t.Fatalf("changes: %v %+v", err, changes)
	}

	// A deletion that names a different routing policy does not match.
	stale := *wrr
	stale.RoutingPolicy = &dns.RRSetRoutingPolicy{Wrr: &dns.RRSetRoutingPolicyWrrPolicy{
		Items: []*dns.RRSetRoutingPolicyWrrPolicyWrrPolicyItem{{Weight: 1, Rrdatas: []string{"1.1.1.1"}}},
	}}
	_, err = svc.Changes.Create(testProject, "z", &dns.Change{Deletions: []*dns.ResourceRecordSet{&stale}}).Do()
	wantAPIError(t, err, http.StatusPreconditionFailed, "conditionNotMet")

	patched, err := svc.ResourceRecordSets.Patch(testProject, "z", "w.ex.com.", "A",
		&dns.ResourceRecordSet{Rrdatas: []string{"3.3.3.3"}}).Do()
	if err != nil || patched.RoutingPolicy != nil || len(patched.Rrdatas) != 1 {
		t.Fatalf("patch to static: %v %+v", err, patched)
	}
}

func TestSDKRecordSetRejected(t *testing.T) {
	svc := newDNSService(t)
	mustZone(t, svc, &dns.ManagedZone{Name: "z", DnsName: "ex.com.", Description: "d"})

	for _, rr := range []*dns.ResourceRecordSet{
		{Name: "a.ex.com.", Type: "MX", Ttl: 1, Rrdatas: []string{"mail.ex.com."}},
		{Name: "a.ex.com.", Type: "CNAME", Ttl: 1, Rrdatas: []string{"b.ex.com"}},
		{Name: "a.ex.com.", Type: "ZZZ", Ttl: 1, Rrdatas: []string{"x"}},
		{Name: "a.ex.com.", Type: "A", Ttl: 1, RoutingPolicy: &dns.RRSetRoutingPolicy{}},
	} {
		_, err := svc.Changes.Create(testProject, "z", &dns.Change{Additions: []*dns.ResourceRecordSet{rr}}).Do()
		wantAPIError(t, err, http.StatusBadRequest, "invalid")
	}

	sets, err := svc.ResourceRecordSets.List(testProject, "z").Do()
	if err != nil || len(sets.Rrsets) != 2 {
		t.Fatalf("zone changed by rejected adds: %v %+v", err, sets)
	}
}

func TestSDKZonePatchClearsAndUpdateReplaces(t *testing.T) {
	svc := newDNSService(t)
	mustZone(t, svc, &dns.ManagedZone{
		Name: "z", DnsName: "in.ex.", Description: "d", Visibility: "private", Labels: map[string]string{"a": "b"},
		ForwardingConfig: &dns.ManagedZoneForwardingConfig{
			TargetNameServers: []*dns.ManagedZoneForwardingConfigNameServerTarget{{Ipv4Address: "10.0.0.1"}},
		},
	})

	peer := &dns.ManagedZonePeeringConfig{TargetNetwork: &dns.ManagedZonePeeringConfigTargetNetwork{
		NetworkUrl: "https://www.googleapis.com/compute/v1/projects/demo/global/networks/n",
	}}

	// Setting peering while forwarding is still stored stays an error.
	_, err := svc.ManagedZones.Patch(testProject, "z", &dns.ManagedZone{PeeringConfig: peer}).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")

	_, err = svc.ManagedZones.Patch(testProject, "z", &dns.ManagedZone{
		PeeringConfig: peer, ForwardingConfig: &dns.ManagedZoneForwardingConfig{ForceSendFields: []string{"TargetNameServers"}},
	}).Do()
	if err != nil {
		t.Fatalf("switch to peering: %v", err)
	}

	got, err := svc.ManagedZones.Get(testProject, "z").Do()
	if err != nil || got.ForwardingConfig != nil || got.PeeringConfig == nil || got.Labels["a"] != "b" {
		t.Fatalf("after patch: %v %+v", err, got)
	}

	if _, err = svc.ManagedZones.Update(testProject, "z", &dns.ManagedZone{Name: "z", DnsName: "in.ex."}).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err = svc.ManagedZones.Get(testProject, "z").Do()
	if err != nil || got.PeeringConfig != nil || got.Description != "" || len(got.Labels) != 0 || got.DnsName != "in.ex." {
		t.Fatalf("after update: %v %+v", err, got)
	}
}

func TestSDKZoneAndPolicyRules(t *testing.T) {
	svc := newDNSService(t)

	_, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{Name: "v", DnsName: "v.com.", Visibility: "weird"}).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")

	mustZone(t, svc, &dns.ManagedZone{
		Name: "s", DnsName: "s.com.", DnssecConfig: &dns.ManagedZoneDnsSecConfig{State: "on"},
	})

	_, err = svc.ManagedZones.Patch(testProject, "s", &dns.ManagedZone{
		DnssecConfig: &dns.ManagedZoneDnsSecConfig{State: "on", NonExistence: "nsec"},
	}).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")

	nets := []*dns.PolicyNetwork{{NetworkUrl: "https://www.googleapis.com/compute/v1/projects/demo/global/networks/n"}}
	if _, err = svc.Policies.Create(testProject, &dns.Policy{Name: "a", Networks: nets}).Do(); err != nil {
		t.Fatalf("policy: %v", err)
	}

	_, err = svc.Policies.Create(testProject, &dns.Policy{Name: "b", Networks: nets}).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")
}

func rawCall(t *testing.T, method, url, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(out)
}

func newRawDNS(t *testing.T, d dnsdriver.DNS) string {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudDNS: d}))
	t.Cleanup(ts.Close)

	return ts.URL + "/dns/v1/projects/demo/managedZones"
}

func TestRoutingZeroValuesAreEmitted(t *testing.T) {
	base := newRawDNS(t, cloudemu.NewGCP(config.WithGCPProjects(testProject)).CloudDNS)
	rawCall(t, http.MethodPost, base, `{"name":"z","dnsName":"ex.com."}`)

	for name, policy := range map[string]string{
		"w": `{"wrr":{"items":[{"weight":1,"rrdatas":["1.1.1.1"]},{"weight":0,"rrdatas":["2.2.2.2"]}]}}`,
		"g": `{"geo":{"items":[{"location":"us-east1","rrdatas":["1.1.1.1"]}]}}`,
		"p": `{"healthCheck":"hc","primaryBackup":{"primaryTargets":{"externalEndpoints":["8.8.8.8"]},` +
			`"backupGeoTargets":{"items":[{"location":"us-east1","rrdatas":["1.1.1.1"]}]}}}`,
	} {
		code, body := rawCall(t, http.MethodPost, base+"/z/rrsets",
			`{"name":"`+name+`.ex.com.","type":"A","ttl":1,"routingPolicy":`+policy+`}`)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}

	_, body := rawCall(t, http.MethodGet, base+"/z/rrsets", "")
	for _, want := range []string{`"weight":0`, `"enableFencing":false`, `"trickleTraffic":0`} {
		if !strings.Contains(body, want) {
			t.Errorf("list is missing %s: %s", want, body)
		}
	}
}

func TestSDKDNSSECPatchMergesAndUpdateReplaces(t *testing.T) {
	svc := newDNSService(t)
	mustZone(t, svc, &dns.ManagedZone{
		Name: "s", DnsName: "s.com.", DnssecConfig: &dns.ManagedZoneDnsSecConfig{State: "on", NonExistence: "nsec"},
	})

	patch := func(c *dns.ManagedZoneDnsSecConfig) error {
		_, err := svc.ManagedZones.Patch(testProject, "s", &dns.ManagedZone{DnssecConfig: c}).Do()
		return err
	}

	if err := patch(&dns.ManagedZoneDnsSecConfig{State: "on"}); err != nil {
		t.Fatalf("state only: %v", err)
	}

	wantAPIError(t, patch(&dns.ManagedZoneDnsSecConfig{NonExistence: "nsec3"}), http.StatusBadRequest, "invalid")

	_, err := svc.ManagedZones.Update(testProject, "s", &dns.ManagedZone{
		Name: "s", DnsName: "s.com.", DnssecConfig: &dns.ManagedZoneDnsSecConfig{State: "on"},
	}).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")

	got, err := svc.ManagedZones.Get(testProject, "s").Do()
	if err != nil || got.DnssecConfig.State != "on" || got.DnssecConfig.NonExistence != "nsec" {
		t.Fatalf("config: %v %+v", err, got.DnssecConfig)
	}
}

// plainDNS hides the GCP extras, like a wrapper that does not forward them.
type plainDNS struct {
	dnsdriver.DNS
	dnsdriver.GCPZones
}

// TestWrappedDriverRejectedChangeKeepsRecords runs the handler on a provider
// with the chaos engine in its chain: a change with a bad addition is refused
// as a whole, so its deletion does not happen either.
func TestWrappedDriverRejectedChangeKeepsRecords(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	base := newRawDNS(t, cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithInterceptors(engine)).CloudDNS)
	rawCall(t, http.MethodPost, base, `{"name":"z","dnsName":"ex.com."}`)

	old := `{"name":"a.ex.com.","type":"A","ttl":1,"rrdatas":["1.1.1.1"]}`
	rawCall(t, http.MethodPost, base+"/z/rrsets", old)

	for _, bad := range []string{
		`{"name":"a.ex.com.","type":"A","ttl":1,"rrdatas":["nope"]}`,
		`{"name":"m.ex.com.","type":"MX","ttl":1,"rrdatas":["nope"]}`,
	} {
		code, body := rawCall(t, http.MethodPost, base+"/z/changes", `{"deletions":[`+old+`],"additions":[`+bad+`]}`)
		if code != http.StatusBadRequest {
			t.Fatalf("change: %d %s", code, body)
		}

		if code, body = rawCall(t, http.MethodGet, base+"/z/rrsets/a.ex.com./A", ""); code != http.StatusOK {
			t.Fatalf("record lost: %d %s", code, body)
		}
	}

	code, body := rawCall(t, http.MethodGet, base+"/z/changes?sortOrder=descending&maxResults=1", "")
	if code != http.StatusOK || !strings.Contains(body, `"id":"1"`) || !strings.Contains(body, "nextPageToken") {
		t.Fatalf("changes: %d %s", code, body)
	}

	engine.Apply(chaos.ServiceOutage("dns", time.Hour))

	if code, body = rawCall(t, http.MethodGet, base+"/z/rrsets/a.ex.com./A", ""); code < http.StatusInternalServerError {
		t.Fatalf("read during a dns outage: %d %s", code, body)
	}
}

// TestPlainDriverChangeNotImplemented: changes are checked and applied by the
// provider as one unit, so a driver that hides that answers 501 and the zone
// keeps its records.
func TestPlainDriverChangeNotImplemented(t *testing.T) {
	d := cloudemu.NewGCP(config.WithGCPProjects(testProject)).CloudDNS
	base := newRawDNS(t, plainDNS{DNS: d, GCPZones: d})
	rawCall(t, http.MethodPost, base, `{"name":"z","dnsName":"ex.com."}`)

	zones, err := d.ListZones(context.Background(), scope.Scope{})
	if err != nil || len(zones) != 1 {
		t.Fatalf("zones: %v %d", err, len(zones))
	}

	if _, err = d.CreateRecord(context.Background(), dnsdriver.RecordConfig{
		ZoneID: zones[0].ID, Name: "a.ex.com.", Type: "A", TTL: 1, Values: []string{"1.1.1.1"},
	}); err != nil {
		t.Fatal(err)
	}

	old := `{"name":"a.ex.com.","type":"A","ttl":1,"rrdatas":["1.1.1.1"]}`

	code, body := rawCall(t, http.MethodPost, base+"/z/changes",
		`{"deletions":[`+old+`],"additions":[{"name":"b.ex.com.","type":"A","ttl":1,"rrdatas":["2.2.2.2"]}]}`)
	if code != http.StatusNotImplemented {
		t.Fatalf("change on a plain driver: %d %s", code, body)
	}

	if code, body = rawCall(t, http.MethodGet, base+"/z/rrsets/a.ex.com./A", ""); code != http.StatusOK {
		t.Fatalf("record lost: %d %s", code, body)
	}
}
