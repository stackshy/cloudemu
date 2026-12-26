package vpc_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	computev1 "google.golang.org/api/compute/v1"
)

func insertCustomNet(ctx context.Context, t *testing.T, svc *computev1.Service, name string, cidrs ...string) {
	t.Helper()

	if _, err := svc.Networks.Insert(testProject, &computev1.Network{
		Name: name, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("insert %s: %v", name, err)
	}

	for i, cidr := range cidrs {
		if _, err := svc.Subnetworks.Insert(testProject, testRegion, &computev1.Subnetwork{
			Name: fmt.Sprintf("%s-s%d", name, i), Network: "global/networks/" + name, IpCidrRange: cidr,
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("insert subnet of %s: %v", name, err)
		}
	}
}

func addPeeringTo(ctx context.Context, svc *computev1.Service, network, name, peer string, importRoutes bool) error {
	_, err := svc.Networks.AddPeering(testProject, network, &computev1.NetworksAddPeeringRequest{
		NetworkPeering: &computev1.NetworkPeering{
			Name: name, Network: "projects/" + testProject + "/global/networks/" + peer,
			ExchangeSubnetRoutes: true, ImportCustomRoutes: importRoutes,
		},
	}).Context(ctx).Do()

	return err
}

// TestConcurrentAddPeeringKeepsEveryEntry checks that parallel addPeering
// calls on one network all land in its peerings[].
func TestConcurrentAddPeeringKeepsEveryEntry(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	const n = 8

	insertCustomNet(ctx, t, svc, "hub")

	for i := range n {
		insertCustomNet(ctx, t, svc, fmt.Sprintf("spoke%d", i))
	}

	errs := make(chan error, n)

	var wg sync.WaitGroup

	for i := range n {
		wg.Add(1)

		go func() {
			defer wg.Done()

			errs <- addPeeringTo(ctx, svc, "hub", fmt.Sprintf("p%d", i), fmt.Sprintf("spoke%d", i), false)
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("addPeering: %v", err)
		}
	}

	hub, err := svc.Networks.Get(testProject, "hub").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get hub: %v", err)
	}

	if len(hub.Peerings) != n {
		t.Fatalf("hub has %d peerings, want %d", len(hub.Peerings), n)
	}
}

// TestAddPeeringRejections checks the 400s real GCP returns: a duplicate
// peering name, a second peering to the same peer network, and a peering that
// would go ACTIVE between networks with overlapping subnet ranges.
func TestAddPeeringRejections(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "va", "10.1.0.0/24")
	insertCustomNet(ctx, t, svc, "vb", "10.2.0.0/24")
	insertCustomNet(ctx, t, svc, "vc", "10.1.0.128/25")

	if err := addPeeringTo(ctx, svc, "va", "a-b", "vb", false); err != nil {
		t.Fatalf("addPeering a-b: %v", err)
	}

	wantStatus(t, "duplicate name", addPeeringTo(ctx, svc, "va", "a-b", "vc", false), http.StatusBadRequest)
	wantStatus(t, "same peer twice", addPeeringTo(ctx, svc, "va", "a-b-2", "vb", false), http.StatusBadRequest)

	if err := addPeeringTo(ctx, svc, "va", "a-c", "vc", false); err != nil {
		t.Fatalf("one-sided peering with an overlapping network: %v", err)
	}

	wantStatus(t, "overlapping ranges", addPeeringTo(ctx, svc, "vc", "c-a", "va", false), http.StatusBadRequest)
}

// TestPartialUpdatePeeringKeepsOmittedFlags checks that updatePeering changes
// only the route flags the request sets.
func TestPartialUpdatePeeringKeepsOmittedFlags(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "ua")
	insertCustomNet(ctx, t, svc, "ub")

	if err := addPeeringTo(ctx, svc, "ua", "u", "ub", true); err != nil {
		t.Fatalf("addPeering: %v", err)
	}

	if _, err := svc.Networks.UpdatePeering(testProject, "ua", &computev1.NetworksUpdatePeeringRequest{
		NetworkPeering: &computev1.NetworkPeering{Name: "u", ExportCustomRoutes: true},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("updatePeering: %v", err)
	}

	p := wantPeering(ctx, t, svc, "ua", "u", "INACTIVE")
	if !p.ExportCustomRoutes || !p.ImportCustomRoutes || !p.ExportSubnetRoutesWithPublicIp {
		t.Errorf("export=%v import=%v exportPublic=%v want all true",
			p.ExportCustomRoutes, p.ImportCustomRoutes, p.ExportSubnetRoutesWithPublicIp)
	}
}

// TestAddPeeringNameValidation (GCP-108): a peering name must comply with
// RFC1035, in networkPeering and in the older top-level field.
func TestAddPeeringNameValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, n := range []string{"pn-a", "pn-b"} {
		st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"`+n+`","autoCreateSubnetworks":false}`)
		wantCode(t, "seed "+n, st, http.StatusOK, b)
	}

	const add = "global/networks/pn-a/addPeering"

	for _, name := range []string{"BAD_NAME", "1abc", "abc-", strings.Repeat("a", 64)} {
		for field, body := range map[string]string{
			"networkPeering.name": `{"networkPeering":{"name":"` + name + `","network":"global/networks/pn-b"}}`,
			"name":                `{"name":"` + name + `","peerNetwork":"global/networks/pn-b"}`,
		} {
			st, b := rawCall(t, ts, "POST", add, body)
			wantCode(t, body, st, http.StatusBadRequest, b)

			if want := "'" + field + "': '" + name + "'"; !strings.Contains(errMessage(b), want) {
				t.Errorf("%s: message %q, want it to contain %q", body, errMessage(b), want)
			}
		}
	}

	st, b := rawCall(t, ts, "POST", add,
		`{"networkPeering":{"name":"`+strings.Repeat("a", 63)+`","network":"global/networks/pn-b"}}`)
	wantCode(t, "63-character name", st, http.StatusOK, b)
}

// TestPeeringEnumValidation (GCP-109): addPeering and updatePeering accept only
// the documented stackType and updateStrategy values, and an unspecified
// update strategy is INDEPENDENT.
func TestPeeringEnumValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	for _, n := range []string{"pe-a", "pe-b"} {
		st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"`+n+`","autoCreateSubnetworks":false}`)
		wantCode(t, "seed "+n, st, http.StatusOK, b)
	}

	call := func(method, action, fields string) (int, map[string]any) {
		return rawCall(t, ts, method, "global/networks/pe-a/"+action,
			`{"networkPeering":{"name":"p1","network":"global/networks/pe-b"`+fields+`}}`)
	}

	reject := func(method, action string) {
		t.Helper()

		for _, field := range []string{"stackType", "updateStrategy"} {
			st, b := call(method, action, `,"`+field+`":"BOGUS"`)
			wantCode(t, action+" "+field, st, http.StatusBadRequest, b)

			if want := "'networkPeering." + field + "': 'BOGUS'"; !strings.Contains(errMessage(b), want) {
				t.Errorf("%s %s: message %q, want it to contain %q", action, field, errMessage(b), want)
			}
		}
	}

	want := func(stackType, updateStrategy string) {
		t.Helper()

		st, b := rawCall(t, ts, "GET", "global/networks/pe-a", "")
		wantCode(t, "get", st, http.StatusOK, b)

		p := b["peerings"].([]any)[0].(map[string]any)
		if p["stackType"] != stackType || p["updateStrategy"] != updateStrategy {
			t.Errorf("stackType=%v updateStrategy=%v, want %s and %s",
				p["stackType"], p["updateStrategy"], stackType, updateStrategy)
		}
	}

	reject("POST", "addPeering")

	st, b := call("POST", "addPeering", `,"updateStrategy":"UNSPECIFIED"`)
	wantCode(t, "addPeering", st, http.StatusOK, b)
	want("IPV4_ONLY", "INDEPENDENT")

	reject("PATCH", "updatePeering")
	want("IPV4_ONLY", "INDEPENDENT")

	st, b = call("PATCH", "updatePeering", `,"stackType":"IPV4_IPV6","updateStrategy":"CONSENSUS"`)
	wantCode(t, "updatePeering", st, http.StatusOK, b)
	want("IPV4_IPV6", "CONSENSUS")

	st, b = call("PATCH", "updatePeering", `,"updateStrategy":"UNSPECIFIED"`)
	wantCode(t, "updatePeering UNSPECIFIED", st, http.StatusOK, b)
	want("IPV4_IPV6", "CONSENSUS")
}

// TestSubnetOverlapWithPeerRejected (GCP-103): a new subnetwork, a new secondary
// range and an expanded primary range may not overlap a range of an actively
// peered network, or of another network peered with that one.
func TestSubnetOverlapWithPeerRejected(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	insertCustomNet(ctx, t, svc, "ov-a", "10.60.0.0/24")
	insertCustomNet(ctx, t, svc, "ov-b")
	insertCustomNet(ctx, t, svc, "ov-c", "10.70.0.0/24")

	peer := func(network, name, to string) {
		t.Helper()

		if err := addPeeringTo(ctx, svc, network, name, to, false); err != nil {
			t.Fatalf("addPeering %s: %v", name, err)
		}
	}

	insert := func(name, cidr string, secondary ...*computev1.SubnetworkSecondaryRange) error {
		_, err := svc.Subnetworks.Insert(testProject, testRegion, &computev1.Subnetwork{
			Name: name, Network: "global/networks/ov-b", IpCidrRange: cidr, SecondaryIpRanges: secondary,
		}).Context(ctx).Do()

		return err
	}

	pods := func(cidr string) *computev1.SubnetworkSecondaryRange {
		return &computev1.SubnetworkSecondaryRange{RangeName: "pods", IpCidrRange: cidr}
	}

	// A one-sided peering is INACTIVE and exchanges no routes.
	peer("ov-b", "b-a", "ov-a")

	if err := insert("inactive", "10.60.0.0/24"); err != nil {
		t.Fatalf("insert over an INACTIVE peering: %v", err)
	}

	if _, err := svc.Subnetworks.Delete(testProject, testRegion, "inactive").Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	peer("ov-a", "a-b", "ov-b")
	peer("ov-a", "a-c", "ov-c")
	peer("ov-c", "c-a", "ov-a")

	wantStatus(t, "same range", insert("s1", "10.60.0.0/24"), http.StatusBadRequest)
	wantStatus(t, "containing range", insert("s1", "10.60.0.0/16"), http.StatusBadRequest)
	wantStatus(t, "secondary range", insert("s1", "10.61.0.0/24", pods("10.60.0.128/25")), http.StatusBadRequest)
	wantStatus(t, "range of the peer's peer", insert("s1", "10.70.0.0/24"), http.StatusBadRequest)

	if err := insert("s1", "10.60.1.0/24", pods("10.62.0.0/24")); err != nil {
		t.Fatalf("insert free ranges: %v", err)
	}

	_, err := svc.Subnetworks.ExpandIpCidrRange(testProject, testRegion, "s1",
		&computev1.SubnetworksExpandIpCidrRangeRequest{IpCidrRange: "10.60.0.0/23"}).Context(ctx).Do()
	wantStatus(t, "expand into the peer", err, http.StatusBadRequest)

	got, err := svc.Subnetworks.Get(testProject, testRegion, "s1").Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	patch := func(cidr string) error {
		_, err := svc.Subnetworks.Patch(testProject, testRegion, "s1", &computev1.Subnetwork{
			Fingerprint: got.Fingerprint, SecondaryIpRanges: []*computev1.SubnetworkSecondaryRange{pods(cidr)},
		}).Context(ctx).Do()

		return err
	}

	wantStatus(t, "patch secondary range", patch("10.60.0.0/28"), http.StatusBadRequest)

	if err := patch("10.63.0.0/24"); err != nil {
		t.Fatalf("patch to a free range: %v", err)
	}
}

// TestConcurrentPeeringAndSubnetNeverOverlap (GCP-103): of an addPeering that
// activates a peering and a subnetwork insert that overlaps it, one must fail.
func TestConcurrentPeeringAndSubnetNeverOverlap(t *testing.T) {
	ctx := context.Background()
	svc := newComputeV1(t)

	const rounds = 20

	for i := range rounds {
		a, b := fmt.Sprintf("cc-a%d", i), fmt.Sprintf("cc-b%d", i)

		insertCustomNet(ctx, t, svc, a, "10.60.0.0/24")
		insertCustomNet(ctx, t, svc, b)

		if err := addPeeringTo(ctx, svc, a, "p1", b, false); err != nil {
			t.Fatalf("addPeering p1: %v", err)
		}

		var (
			wg                 sync.WaitGroup
			peerErr, subnetErr error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			peerErr = addPeeringTo(ctx, svc, b, "p2", a, false)
		}()

		go func() {
			defer wg.Done()

			_, subnetErr = svc.Subnetworks.Insert(testProject, testRegion, &computev1.Subnetwork{
				Name: b, Network: "global/networks/" + b, IpCidrRange: "10.60.0.0/24",
			}).Context(ctx).Do()
		}()

		wg.Wait()

		if (peerErr == nil) == (subnetErr == nil) {
			t.Fatalf("round %d: addPeering error = %v, subnet insert error = %v, want exactly one", i, peerErr, subnetErr)
		}
	}
}
