package vpcaccess

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

func newMock(t *testing.T) *Mock {
	t.Helper()

	return New(config.NewOptions(config.WithProjectID("p")), operations.New(config.RealClock{}, operations.Limits{}))
}

func rawFields(kv map[string]string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range kv {
		out[k] = json.RawMessage(`"` + v + `"`)
	}

	return out
}

func TestConnectorCRUD(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	cfg := &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28"}),
	}

	res, op, err := m.CreateConnector(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	if !op.Done || op.Type != "create" {
		t.Fatalf("op = %+v", op)
	}

	if res.CreateTime.IsZero() || res.UpdateTime.IsZero() {
		t.Fatalf("computed timestamps missing: %+v", res)
	}

	got, err := m.GetConnector(ctx, "p", "us-central1", "conn")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}

	if string(got.Fields["network"]) != `"default"` {
		t.Fatalf("network not stored: %s", got.Fields["network"])
	}

	// Duplicate create -> AlreadyExists.
	if _, _, err := m.CreateConnector(ctx, cfg); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate create err = %v, want AlreadyExists", err)
	}

	// Deep-clone isolation: mutating the returned Fields must not affect the store.
	got.Fields["network"] = json.RawMessage(`"tampered"`)

	again, err := m.GetConnector(ctx, "p", "us-central1", "conn")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}

	if string(again.Fields["network"]) != `"default"` {
		t.Fatalf("store aliased by returned value: %s", again.Fields["network"])
	}
}

func TestConnectorListScoping(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	for i, id := range []string{"conn-a", "conn-b"} {
		if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: id,
			Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8." + string(rune('0'+i)) + ".0/28"}),
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	// A connector in a different region must not leak into the scope.
	if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "europe-west1", ID: "conn-c",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.9.0.0/28"}),
	}); err != nil {
		t.Fatalf("create c: %v", err)
	}

	list, err := m.ListConnectors(ctx, "p", "us-central1")
	if err != nil {
		t.Fatalf("ListConnectors: %v", err)
	}

	if len(list) != 2 {
		t.Fatalf("list scoped to region should be 2, got %d", len(list))
	}
}

func TestConnectorPatchMasked(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28", "machineType": "e2-micro"}),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	_, op, err := m.PatchConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: map[string]json.RawMessage{"minInstances": json.RawMessage(`5`)},
	}, []string{"minInstances"})
	if err != nil {
		t.Fatalf("PatchConnector: %v", err)
	}

	if !op.Done || op.Type != "update" {
		t.Fatalf("op = %+v", op)
	}

	got, err := m.GetConnector(ctx, "p", "us-central1", "conn")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}

	if string(got.Fields["minInstances"]) != `5` {
		t.Fatalf("minInstances not patched: %s", got.Fields["minInstances"])
	}

	// Unmasked field survives.
	if string(got.Fields["network"]) != `"default"` {
		t.Fatalf("unmasked network mutated: %s", got.Fields["network"])
	}
}

func TestConnectorDeleteAndNotFound(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, err := m.GetConnector(ctx, "p", "us-central1", "ghost"); !cerrors.IsNotFound(err) {
		t.Fatalf("GetConnector missing err = %v, want NotFound", err)
	}

	if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28"}),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	op, err := m.DeleteConnector(ctx, "p", "us-central1", "conn")
	if err != nil {
		t.Fatalf("DeleteConnector: %v", err)
	}

	if !op.Done || op.Type != "delete" {
		t.Fatalf("op = %+v", op)
	}

	if _, err := m.GetConnector(ctx, "p", "us-central1", "conn"); !cerrors.IsNotFound(err) {
		t.Fatalf("expected NotFound after delete, got %v", err)
	}

	if _, err := m.DeleteConnector(ctx, "p", "us-central1", "conn"); !cerrors.IsNotFound(err) {
		t.Fatalf("delete missing err = %v, want NotFound", err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28"}),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock(t)
	if err := restored.Restore(ctx, blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := restored.GetConnector(ctx, "p", "us-central1", "conn")
	if err != nil {
		t.Fatalf("GetConnector after restore: %v", err)
	}

	if string(got.Fields["network"]) != `"default"` {
		t.Fatalf("restored connector missing network: %s", got.Fields["network"])
	}
}

func TestConnectorValidation(t *testing.T) {
	ctx := context.Background()
	body := func(network, cidr string) map[string]json.RawMessage {
		return rawFields(map[string]string{"network": network, "ipCidrRange": cidr})
	}

	tests := []struct {
		name   string
		id     string
		fields map[string]json.RawMessage
		bad    bool
	}{
		{"ok", "conn-1", body("default", "10.8.0.0/28"), false},
		{"uppercase id", "BadId", body("default", "10.8.0.0/28"), true},
		{"underscore id", "bad_id", body("default", "10.8.0.0/28"), true},
		{"single char id", "a", body("default", "10.8.0.0/28"), true},
		{"too long id", "a1234567890123456789012345", body("default", "10.8.0.0/28"), true},
		{"slash 27", "conn-1", body("default", "10.8.0.0/27"), true},
		{"bogus cidr", "conn-1", body("default", "bogus"), true},
		{"unaligned cidr", "conn-1", body("default", "10.8.0.1/28"), true},
		{"no network", "conn-1", rawFields(map[string]string{"ipCidrRange": "10.8.0.0/28"}), true},
		{"no range", "conn-1", rawFields(map[string]string{"network": "default"}), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := newMock(t).CreateConnector(ctx, &vpcdriver.Config{
				Project: "p", Location: "us-central1", ID: tt.id, Fields: tt.fields,
			})
			if tt.bad && !cerrors.IsInvalidArgument(err) {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}

			if !tt.bad && err != nil {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestConnectorRangeOverlap(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	create := func(id, network, cidr string) error {
		_, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: id,
			Fields: rawFields(map[string]string{"network": network, "ipCidrRange": cidr}),
		})

		return err
	}

	if err := create("conn-a", "default", "10.8.0.0/28"); err != nil {
		t.Fatalf("first: %v", err)
	}

	if err := create("conn-b", "projects/p/global/networks/default", "10.8.0.0/28"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("same range on same network: err = %v, want InvalidArgument", err)
	}

	if err := create("conn-c", "other", "10.8.0.0/28"); err != nil {
		t.Fatalf("same range on a different network must be allowed: %v", err)
	}

	if err := create("conn-d", "default", "10.8.0.16/28"); err != nil {
		t.Fatalf("disjoint range: %v", err)
	}
}

func TestConnectorDefaults(t *testing.T) {
	res, _, err := newMock(t).CreateConnector(context.Background(), &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28"}),
	})
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	for field, want := range map[string]string{
		"minInstances": `2`, "maxInstances": `10`, "minThroughput": `200`, "maxThroughput": `1000`,
		"machineType": `"e2-micro"`, "state": `"READY"`, "connectedProjects": `[]`,
	} {
		if got := string(res.Fields[field]); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
}

// subnetList is a SubnetSource with fixed subnets.
type subnetList []netdriver.SubnetInfo

func (l subnetList) DescribeSubnets(context.Context, []string) ([]netdriver.SubnetInfo, error) {
	return l, nil
}

func TestConnectorSubnet(t *testing.T) {
	m := newMock(t)
	m.SetSubnetSource(subnetList{
		{ID: "id-1", CIDRBlock: "10.0.0.0/28", AvailabilityZone: "us-central1", Tags: map[string]string{netdriver.GCPSubnetNameTag: "a"}},
		{ID: "id-2", CIDRBlock: "10.0.1.0/28", AvailabilityZone: "us-central1"},
	})

	create := func(id, subnet string) error {
		_, _, err := m.CreateConnector(context.Background(), &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: id,
			Fields: map[string]json.RawMessage{"subnet": json.RawMessage(subnet)},
		})

		return err
	}

	for _, tt := range []struct {
		id, subnet string
		want       func(error) bool
	}{
		{"by-tag-id", `{"name":"id-1"}`, cerrors.IsNotFound},
		{"by-name", `{"name":"a"}`, nil},
		{"again", `{"name":"a","projectId":"p"}`, cerrors.IsInvalidArgument},
		{"wildcard-dash", `{"name":"a","projectId":"-"}`, cerrors.IsInvalidArgument},
		{"wildcard-underscore", `{"name":"a","projectId":"_"}`, cerrors.IsInvalidArgument},
		{"untagged", `{"name":"id-2"}`, nil},
		{"bad-key", `{"name":"a","region":"r"}`, cerrors.IsInvalidArgument},
		{"bad-type", `{"name":3}`, cerrors.IsInvalidArgument},
	} {
		if err := create(tt.id, tt.subnet); (tt.want == nil && err != nil) || (tt.want != nil && !tt.want(err)) {
			t.Errorf("%s: err = %v", tt.id, err)
		}
	}
}

// networkCheckFunc adapts a function to NetworkChecker.
type networkCheckFunc func(ctx context.Context, network, cidr string) error

func (f networkCheckFunc) CheckConnectorRangeGCP(ctx context.Context, network, cidr string) error {
	return f(ctx, network, cidr)
}

func TestConnectorNetworkCheckInProvider(t *testing.T) {
	m := newMock(t)
	m.SetNetworkChecker(networkCheckFunc(func(_ context.Context, network, cidr string) error {
		if network == "ghost" {
			return cerrors.Newf(cerrors.NotFound, "network %q was not found", network)
		}

		if cidr == "10.20.0.0/28" {
			return cerrors.Newf(cerrors.InvalidArgument, "conflicts with existing subnetwork")
		}

		return nil
	}))

	ctx := context.Background()

	create := func(id, network, cidr string) error {
		_, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: id,
			Fields: rawFields(map[string]string{"network": network, "ipCidrRange": cidr}),
		})

		return err
	}

	if err := create("c-ghost", "ghost", "10.8.0.0/28"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing network err = %v, want NotFound", err)
	}

	if err := create("c-overlap", "default", "10.20.0.0/28"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("overlapping range err = %v, want InvalidArgument", err)
	}

	if err := create("c-ok", "default", "10.8.0.0/28"); err != nil {
		t.Fatalf("valid network connector err = %v", err)
	}
}

func TestConnectorPatchNetworkEquivalence(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "conn",
		Fields: rawFields(map[string]string{"network": "n1", "ipCidrRange": "10.8.0.0/28"}),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	tests := []struct {
		name    string
		network string
		wantErr bool
	}{
		{"bare same", "n1", false},
		{"relative same project", "projects/p/global/networks/n1", false},
		{"full url same project", "https://www.googleapis.com/compute/v1/projects/p/global/networks/n1", false},
		{"no project path", "global/networks/n1", false},
		{"different project", "projects/other/global/networks/n1", true},
		{"different network", "projects/p/global/networks/n2", true},
		{"empty network", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := map[string]json.RawMessage{}
			if tt.network != "" {
				fields["network"] = json.RawMessage(`"` + tt.network + `"`)
			}

			_, _, err := m.PatchConnector(ctx, &vpcdriver.Config{
				Project: "p", Location: "us-central1", ID: "conn", Fields: fields,
			}, []string{"network"})
			if tt.wantErr && !cerrors.IsInvalidArgument(err) {
				t.Fatalf("patch network %q: err = %v, want InvalidArgument", tt.network, err)
			}

			if !tt.wantErr && err != nil {
				t.Fatalf("patch network %q: err = %v", tt.network, err)
			}
		})
	}
}

func TestParseExactInt32(t *testing.T) {
	tests := []struct {
		in   string
		want int32
		ok   bool
	}{
		{"0", 0, true},
		{"-0", 0, true},
		{"0.0", 0, true},
		{"0e9999999999", 0, true},
		{"4", 4, true},
		{"4.0", 4, true},
		{"4.0000000000000000", 4, true},
		{"40e-1", 4, true},
		{"0.4e1", 4, true},
		{"4e+0", 4, true},
		{"1000000e-6", 1, true},
		{"2147483647", 2147483647, true},
		{"-2147483648", -2147483648, true},
		{"0x1p2", 0, false},
		{"1_0", 0, false},
		{"4.0000000000000001", 0, false},
		{"2.5", 0, false},
		{"4e-1", 0, false},
		{"04", 0, false},
		{"+4", 0, false},
		{" 4", 0, false},
		{"4.", 0, false},
		{".4", 0, false},
		{"0eabc", 0, false},
		{"1e9999999999", 0, false},
		{"2147483648", 0, false},
		{"-2147483649", 0, false},
		{"", 0, false},
		{"-", 0, false},
		{"NaN", 0, false},
		{"Inf", 0, false},
	}

	for _, tt := range tests {
		got, ok := parseExactInt32(tt.in)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("parseExactInt32(%q) = (%d, %v), want (%d, %v)", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestConnectorDuplicateFieldAlias(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	_, _, err := m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "dup-mt",
		Fields: map[string]json.RawMessage{
			"network":      json.RawMessage(`"default"`),
			"ipCidrRange":  json.RawMessage(`"10.8.0.0/28"`),
			"machineType":  json.RawMessage(`"f1-micro"`),
			"machine_type": json.RawMessage(`"bad"`),
		},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("duplicate machineType alias err = %v, want InvalidArgument", err)
	}

	_, _, err = m.CreateConnector(ctx, &vpcdriver.Config{
		Project: "p", Location: "us-central1", ID: "dup-sub",
		Fields: map[string]json.RawMessage{
			"subnet": json.RawMessage(`{"name":"a","projectId":"p","project_id":"other"}`),
		},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("duplicate subnet.projectId alias err = %v, want InvalidArgument", err)
	}
}
