package clouddns_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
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
