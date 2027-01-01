package vpc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// waitFwOp fails the test when a firewall mutation or its operation errors.
func waitFwOp(t *testing.T, ctx context.Context, op *gcpcompute.Operation, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("call: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
}

func getFw(t *testing.T, ctx context.Context, c *gcpcompute.FirewallsClient, name string) *computepb.Firewall {
	t.Helper()

	got, err := c.Get(ctx, &computepb.GetFirewallRequest{Project: testProject, Firewall: name})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	return got
}

// TestSDKFirewallPatchAndUpdateMutableFields: PATCH must persist every mutable
// field it carries (description was dropped, a permanent terraform diff), and
// PUT must replace the whole rule so omitted fields reset to their defaults.
func TestSDKFirewallPatchAndUpdateMutableFields(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	client := newFwClient(t, ts.URL, ts.Client())

	op, err := client.Insert(ctx, &computepb.InsertFirewallRequest{
		Project: testProject,
		FirewallResource: &computepb.Firewall{
			Name:         ptrStr("fw-mut"),
			Description:  ptrStr("d-a"),
			Allowed:      []*computepb.Allowed{{IPProtocol: ptrStr("tcp"), Ports: []string{"22"}}},
			SourceRanges: []string{"10.0.0.0/8"},
			TargetTags:   []string{"web"},
		},
	})
	waitFwOp(t, ctx, op, err)

	op, err = client.Patch(ctx, &computepb.PatchFirewallRequest{
		Project: testProject, Firewall: "fw-mut",
		FirewallResource: &computepb.Firewall{
			Description:  ptrStr("d-b"),
			Priority:     ptrInt32(900),
			SourceRanges: []string{"192.168.0.0/16"},
			TargetTags:   []string{"db"},
			Disabled:     ptrBool(true),
			LogConfig:    &computepb.FirewallLogConfig{Enable: ptrBool(true)},
			Allowed:      []*computepb.Allowed{{IPProtocol: ptrStr("udp")}},
		},
	})
	waitFwOp(t, ctx, op, err)

	got := getFw(t, ctx, client, "fw-mut")
	if got.GetDescription() != "d-b" || got.GetPriority() != 900 || !got.GetDisabled() ||
		!got.GetLogConfig().GetEnable() || len(got.GetDenied()) != 0 ||
		len(got.GetSourceRanges()) != 1 || got.GetSourceRanges()[0] != "192.168.0.0/16" ||
		len(got.GetTargetTags()) != 1 || got.GetTargetTags()[0] != "db" ||
		len(got.GetAllowed()) != 1 || got.GetAllowed()[0].GetIPProtocol() != "udp" {
		t.Fatalf("patched firewall = %+v", got)
	}

	op, err = client.Update(ctx, &computepb.UpdateFirewallRequest{
		Project: testProject, Firewall: "fw-mut",
		FirewallResource: &computepb.Firewall{
			Name:         ptrStr("fw-mut"),
			Description:  ptrStr("d-c"),
			Allowed:      []*computepb.Allowed{{IPProtocol: ptrStr("tcp"), Ports: []string{"443"}}},
			SourceRanges: []string{"10.1.0.0/16"},
		},
	})
	waitFwOp(t, ctx, op, err)

	got = getFw(t, ctx, client, "fw-mut")
	if got.GetDescription() != "d-c" || got.GetPriority() != 1000 || got.GetDisabled() ||
		got.GetLogConfig() != nil || len(got.GetDenied()) != 0 || len(got.GetTargetTags()) != 0 ||
		len(got.GetAllowed()) != 1 || got.GetAllowed()[0].GetPorts()[0] != "443" ||
		len(got.GetSourceRanges()) != 1 || got.GetSourceRanges()[0] != "10.1.0.0/16" ||
		got.GetDirection() != "INGRESS" {
		t.Fatalf("updated firewall = %+v", got)
	}

	op, err = client.Patch(ctx, &computepb.PatchFirewallRequest{
		Project: testProject, Firewall: "fw-mut",
		FirewallResource: &computepb.Firewall{Priority: ptrInt32(800)},
	})
	waitFwOp(t, ctx, op, err)

	if got = getFw(t, ctx, client, "fw-mut"); got.GetDescription() != "d-c" || got.GetPriority() != 800 {
		t.Fatalf("priority-only patch = %+v; want description kept", got)
	}
}

// TestSDKFirewallPatchKeepsInsertDescription: a patch that omits description
// keeps the one set at insert.
func TestSDKFirewallPatchKeepsInsertDescription(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	client := newFwClient(t, ts.URL, ts.Client())

	op, err := client.Insert(ctx, &computepb.InsertFirewallRequest{
		Project: testProject,
		FirewallResource: &computepb.Firewall{
			Name:        ptrStr("fw-keep"),
			Description: ptrStr("kept"),
			Allowed:     []*computepb.Allowed{{IPProtocol: ptrStr("tcp")}},
		},
	})
	waitFwOp(t, ctx, op, err)

	op, err = client.Patch(ctx, &computepb.PatchFirewallRequest{
		Project: testProject, Firewall: "fw-keep",
		FirewallResource: &computepb.Firewall{Priority: ptrInt32(10)},
	})
	waitFwOp(t, ctx, op, err)

	if got := getFw(t, ctx, client, "fw-keep"); got.GetDescription() != "kept" || got.GetPriority() != 10 {
		t.Fatalf("got %+v", got)
	}
}

func TestSDKFirewallNetworkImmutable(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := t.Context()
	nets := newNetClient(t, ts.URL, ts.Client())
	fws := newFwClient(t, ts.URL, ts.Client())
	insertNet(t, ctx, nets, "one")
	insertNet(t, ctx, nets, "two")

	rule := &computepb.Firewall{
		Name:    ptrStr("rule"),
		Network: ptrStr("global/networks/one"),
		Allowed: []*computepb.Allowed{{IPProtocol: ptrStr("tcp")}},
	}
	op, err := fws.Insert(ctx, &computepb.InsertFirewallRequest{Project: testProject, FirewallResource: rule})
	waitFwOp(t, ctx, op, err)

	original := getFw(t, ctx, fws, "rule").GetNetwork()
	patch := &computepb.PatchFirewallRequest{Project: testProject, Firewall: "rule", FirewallResource: rule}
	rule.Description = ptrStr("changed")

	for _, ref := range []string{"projects/" + testProject + "/global/networks/two", "projects/other/global/networks/one"} {
		rule.Network = ptrStr(ref)
		_, err = fws.Patch(ctx, patch)
		if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), ref) {
			t.Fatalf("patch network %q: %v, want 400 naming network", ref, err)
		}
	}

	_, err = fws.Update(ctx, &computepb.UpdateFirewallRequest{Project: testProject, Firewall: "rule", FirewallResource: rule})
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("replace network: %v, want 400", err)
	}

	if got := getFw(t, ctx, fws, "rule"); got.GetNetwork() != original || got.GetDescription() != "" {
		t.Fatalf("rejected write changed rule: %v", got)
	}

	rule.Network = ptrStr(original)
	op, err = fws.Patch(ctx, patch)
	waitFwOp(t, ctx, op, err)

	if got := getFw(t, ctx, fws, "rule"); got.GetDescription() != "changed" || got.GetNetwork() != original {
		t.Fatalf("patch with same network: %v", got)
	}

	st, body := rawCall(t, ts, "DELETE", "global/networks/one", "")
	wantCode(t, "delete attached network", st, 400, body)
	st, body = rawCall(t, ts, "DELETE", "global/networks/two", "")
	wantCode(t, "delete unused network", st, 200, body)
}

// TestFirewallPatchWithoutStoredNetwork covers a rule whose stored spec has no
// network (created through the driver): a patch naming its own network succeeds
// and one naming another network is still rejected.
func TestFirewallPatchWithoutStoredNetwork(t *testing.T) {
	ctx := scope.WithProject(t.Context(), testProject)
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: cloudP.VPC, Compute: cloudP.GCE}))
	t.Cleanup(ts.Close)

	nets := newNetClient(t, ts.URL, ts.Client())
	insertNet(t, ctx, nets, "one")
	insertNet(t, ctx, nets, "two")

	vpcs, err := cloudP.VPC.DescribeVPCs(ctx, nil)
	if err != nil {
		t.Fatalf("DescribeVPCs: %v", err)
	}

	for i := range vpcs {
		if vpcs[i].Tags[netdriver.GCPNetworkNameTag] != "one" {
			continue
		}

		if _, err := cloudP.VPC.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{
			Name: "rule", VPCID: vpcs[i].ID, Tags: map[string]string{"cloudemu:gcpFwName": "rule"},
		}); err != nil {
			t.Fatalf("CreateSecurityGroup: %v", err)
		}
	}

	st, body := rawCall(t, ts, "PATCH", "global/firewalls/rule",
		`{"network":"global/networks/two","allowed":[{"IPProtocol":"tcp"}]}`)
	wantCode(t, "patch other network", st, 400, body)

	st, body = rawCall(t, ts, "PATCH", "global/firewalls/rule",
		`{"network":"global/networks/one","allowed":[{"IPProtocol":"tcp"}]}`)
	wantCode(t, "patch own network", st, 200, body)
}

// TestFirewallWriteValidation (GCP-123): the direction of a rule is fixed at
// insert, priority is 0..65535 and every range is a CIDR range. A rejected
// write names the field and leaves the rule as it was.
func TestFirewallWriteValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	const rule = `"network":"global/networks/n1","allowed":[{"IPProtocol":"tcp","ports":["80"]}]`

	st, b = rawCall(t, ts, "POST", "global/firewalls", `{"name":"in","sourceRanges":["10.0.0.0/8"],`+rule+`}`)
	wantCode(t, "seed ingress rule", st, 200, b)

	st, b = rawCall(t, ts, "POST", "global/firewalls", `{"name":"out","direction":"EGRESS",`+rule+`}`)
	wantCode(t, "seed egress rule", st, 200, b)

	bad := []struct{ fields, message string }{
		{`"direction":"BOGUS"`, "'resource.direction': 'BOGUS'"},
		{`"priority":70000`, "'resource.priority': '70000'"},
		{`"priority":-1`, "'resource.priority': '-1'"},
		{`"sourceRanges":["10.0.0.0/8","not-a-cidr"]`, "'resource.sourceRanges[1]': 'not-a-cidr'"},
		{`"destinationRanges":["10.0.0.0/33"]`, "'resource.destinationRanges[0]': '10.0.0.0/33'"},
	}

	writes := []struct{ method, path, name string }{
		{"PATCH", "global/firewalls/in", "in"},
		{"PUT", "global/firewalls/in", "in"},
		{"POST", "global/firewalls", "new"},
	}

	reject := func(method, path, name, fields, message string) {
		t.Helper()

		st, b := rawCall(t, ts, method, path, `{"name":"`+name+`",`+rule+`,`+fields+`}`)
		wantCode(t, method+" "+fields, st, 400, b)

		if !strings.Contains(errMessage(b), message) {
			t.Errorf("%s %s: message %q, want it to contain %q", method, fields, errMessage(b), message)
		}
	}

	for _, w := range writes {
		for _, c := range bad {
			reject(w.method, w.path, w.name, c.fields, c.message)
		}
	}

	reject("PATCH", "global/firewalls/in", "in", `"direction":"EGRESS"`, "'resource.direction': 'EGRESS'")
	reject("PUT", "global/firewalls/out", "out", `"direction":"INGRESS"`, "'resource.direction': 'INGRESS'")

	st, b = rawCall(t, ts, "GET", "global/firewalls/in", "")
	wantCode(t, "get", st, 200, b)

	if b["direction"] != "INGRESS" || b["priority"] != float64(1000) || len(b["sourceRanges"].([]any)) != 1 {
		t.Fatalf("rejected writes changed the rule: %v", b)
	}

	for _, fields := range []string{
		`"direction":"INGRESS","priority":0,"sourceRanges":["0.0.0.0/0"]`,
		`"priority":65535,"sourceRanges":["2001:db8::/32","192.0.2.1/32"]`,
	} {
		st, b = rawCall(t, ts, "PATCH", "global/firewalls/in", `{`+fields+`}`)
		wantCode(t, "valid patch "+fields, st, 200, b)
	}

	// A PUT that omits direction cannot turn an egress rule into an ingress one.
	st, b = rawCall(t, ts, "PUT", "global/firewalls/out", `{"name":"out",`+rule+`}`)
	wantCode(t, "put without direction", st, 200, b)

	if _, b = rawCall(t, ts, "GET", "global/firewalls/out", ""); b["direction"] != "EGRESS" {
		t.Fatalf("direction after PUT without one = %v, want EGRESS", b["direction"])
	}
}

// TestFirewallPatchNullClearsField (GCP-124): firewalls.patch is a JSON merge
// patch, so a null field goes back to its unset value and an omitted one stays.
func TestFirewallPatchNullClearsField(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	st, b = rawCall(t, ts, "POST", "global/firewalls", `{"name":"fw","network":"global/networks/n1","description":"keepme",
		"priority":7,"allowed":[{"IPProtocol":"icmp"}],"sourceRanges":["10.0.0.0/8"],"destinationRanges":["10.1.0.0/16"],
		"sourceTags":["s"],"targetTags":["t"],"sourceServiceAccounts":["a@b.c"],"targetServiceAccounts":["d@e.f"],
		"logConfig":{"enable":true},"disabled":true}`)
	wantCode(t, "seed rule", st, 200, b)

	patch := func(body string) map[string]any {
		t.Helper()

		st, b := rawCall(t, ts, "PATCH", "global/firewalls/fw", body)
		wantCode(t, "patch "+body, st, 200, b)

		st, b = rawCall(t, ts, "GET", "global/firewalls/fw", "")
		wantCode(t, "get", st, 200, b)

		return b
	}

	b = patch(`{"description":null}`)
	if d, ok := b["description"]; ok {
		t.Fatalf("description after null = %v, want none", d)
	}

	if b["priority"] != float64(7) || b["disabled"] != true || b["sourceRanges"] == nil {
		t.Fatalf("null description changed omitted fields: %v", b)
	}

	cleared := []string{"destinationRanges", "sourceTags", "targetTags",
		"sourceServiceAccounts", "targetServiceAccounts", "logConfig", "disabled"}

	b = patch(`{"priority":null,"` + strings.Join(cleared, `":null,"`) + `":null,"sourceRanges":null}`)
	// An ingress rule with no source left is open to every address.
	if got := fmt.Sprint(b["sourceRanges"]); got != "[0.0.0.0/0]" {
		t.Errorf("sourceRanges after null = %s, want [0.0.0.0/0]", got)
	}

	if b["priority"] != float64(1000) {
		t.Errorf("priority after null = %v, want the default 1000", b["priority"])
	}

	for _, field := range cleared {
		if v, ok := b[field]; ok {
			t.Errorf("%s after null = %v, want none", field, v)
		}
	}

	b = patch(`{"allowed":null,"denied":[{"IPProtocol":"tcp"}]}`)
	if b["allowed"] != nil || b["denied"] == nil {
		t.Errorf("allowed=%v denied=%v, want only denied", b["allowed"], b["denied"])
	}

	b = patch(`{"denied":null,"allowed":[{"IPProtocol":"tcp"}]}`)
	if b["denied"] != nil || b["allowed"] == nil {
		t.Errorf("allowed=%v denied=%v, want only allowed", b["allowed"], b["denied"])
	}

	st, b = rawCall(t, ts, "PATCH", "global/firewalls/fw", `{"allowed":null}`)
	wantCode(t, "patch that leaves no rules", st, 400, b)
}

// TestFirewallPortValidation (GCP-112): every port of an allowed or denied entry
// is a port number or an ascending range of them, on every verb that writes a
// rule. Source ranges on an egress rule and destination ranges on an ingress
// rule are valid.
func TestFirewallPortValidation(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	rule := func(name, kind, ports string) string {
		return `{"name":"` + name + `","network":"global/networks/n1","` + kind +
			`":[{"IPProtocol":"icmp"},{"IPProtocol":"tcp","ports":["22",` + ports + `]}]}`
	}

	for _, kind := range []string{"allowed", "denied"} {
		st, b = rawCall(t, ts, "POST", "global/firewalls", rule(kind, kind, `"80"`))
		wantCode(t, "seed "+kind, st, 200, b)

		for _, port := range []string{"99999", "65536", "-1", "http", "", "90-80", "80-65536", "80-90-100", "80-"} {
			want := "'resource." + kind + "[1].ports[1]': '" + port + "'"

			for _, w := range []struct{ method, path, name string }{
				{"POST", "global/firewalls", "new"},
				{"PATCH", "global/firewalls/" + kind, kind},
				{"PUT", "global/firewalls/" + kind, kind},
			} {
				st, b = rawCall(t, ts, w.method, w.path, rule(w.name, kind, `"`+port+`"`))
				if st != 400 || !strings.Contains(errMessage(b), want) {
					t.Errorf("%s %s %q: status %d message %q, want 400 naming %s", w.method, kind, port, st, errMessage(b), want)
				}
			}
		}
	}

	st, b = rawCall(t, ts, "GET", "global/firewalls/new", "")
	wantCode(t, "get a rejected rule", st, 404, b)

	for i, body := range []string{
		rule("ok0", "allowed", `"0","65535","0-65535","12345-12349"`),
		`{"name":"ok1","network":"global/networks/n1","direction":"EGRESS","sourceRanges":["10.0.0.0/8"],"allowed":[{"IPProtocol":"all"}]}`,
		`{"name":"ok2","network":"global/networks/n1","destinationRanges":["10.0.0.0/8"],"allowed":[{"IPProtocol":"all"}]}`,
	} {
		st, b = rawCall(t, ts, "POST", "global/firewalls", body)
		wantCode(t, "valid rule "+string(rune('0'+i)), st, 200, b)
	}
}

// TestFirewallSDKLifecycle inserts a rule that names no network, lists it next
// to the rules of the default network and deletes it.
func TestFirewallSDKLifecycle(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	client := newFwClient(t, ts.URL, ts.Client())

	op, err := client.Insert(ctx, &computepb.InsertFirewallRequest{
		Project: testProject,
		FirewallResource: &computepb.Firewall{
			Name: ptrStr("fw-life"), Allowed: []*computepb.Allowed{{IPProtocol: ptrStr("tcp"), Ports: []string{"22"}}},
		},
	})
	waitFwOp(t, ctx, op, err)

	got := getFw(t, ctx, client, "fw-life")
	if got.GetNetwork() != ts.URL+"/compute/v1/projects/"+testProject+"/global/networks/default" ||
		!slices.Equal(got.GetSourceRanges(), []string{"0.0.0.0/0"}) || got.GetPriority() != 1000 || got.Disabled != nil {
		t.Errorf("defaults: %+v", got)
	}

	if names := listFw(t, ctx, client); !slices.Contains(names, "fw-life") || !slices.Contains(names, "default-allow-ssh") {
		t.Errorf("list: %v", names)
	}

	op, err = client.Delete(ctx, &computepb.DeleteFirewallRequest{Project: testProject, Firewall: "fw-life"})
	waitFwOp(t, ctx, op, err)

	if names := listFw(t, ctx, client); slices.Contains(names, "fw-life") {
		t.Errorf("list after the delete: %v", names)
	}

	_, err = client.Get(ctx, &computepb.GetFirewallRequest{Project: testProject, Firewall: "fw-life"})

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Errorf("get after the delete: %v, want 404", err)
	}
}

// TestFirewallPriorityRange refuses a priority that is not 0 to 65535.
func TestFirewallPriorityRange(t *testing.T) {
	ts := newGCPNetServer(t)

	st, b := rawCall(t, ts, "POST", "global/firewalls", `{"name":"fw","priority":65536,"allowed":[{"IPProtocol":"tcp"}]}`)
	wantCode(t, "priority 65536", st, http.StatusBadRequest, b)
}

func TestFirewallUnknownProtocol(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	client := newFwClient(t, ts.URL, ts.Client())

	_, err := client.Insert(ctx, &computepb.InsertFirewallRequest{
		Project: testProject,
		FirewallResource: &computepb.Firewall{
			Name: ptrStr("fw"), Allowed: []*computepb.Allowed{{IPProtocol: ptrStr("http")}},
		},
	})

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest || !strings.Contains(apiErr.Message, "http") {
		t.Errorf("protocol http = %v, want 400 naming it", err)
	}

	_, err = client.Get(ctx, &computepb.GetFirewallRequest{Project: testProject, Firewall: "fw"})
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Errorf("read after a refused insert = %v, want 404", err)
	}
}

func listFw(t *testing.T, ctx context.Context, c *gcpcompute.FirewallsClient) []string {
	t.Helper()

	var names []string

	it := c.List(ctx, &computepb.ListFirewallsRequest{Project: testProject})

	for {
		f, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return names
		}

		if err != nil {
			t.Fatalf("List: %v", err)
		}

		names = append(names, f.GetName())
	}
}
