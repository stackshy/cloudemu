package vpc

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newFirewallMock(t *testing.T) (*Mock, string) {
	t.Helper()

	m := New(config.NewOptions(config.WithProjectID("p1")))

	v, err := m.CreateVPC(context.Background(), driver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: map[string]string{NetworkNameTag: "net"},
	})
	if err != nil {
		t.Fatal(err)
	}

	return m, v.ID
}

func allowTCP(ports ...string) []driver.GCPFirewallRule {
	return []driver.GCPFirewallRule{{Protocol: "tcp", Ports: ports}}
}

func ptr[T any](v T) *T { return &v }

func TestFirewallDefaults(t *testing.T) {
	ctx := context.Background()
	m, netID := newFirewallMock(t)

	f, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "fw", Network: "global/networks/net", Allowed: allowTCP("22")})
	if err != nil {
		t.Fatal(err)
	}

	if f.Priority != 1000 || f.Direction != "INGRESS" || !slices.Equal(f.SourceRanges, []string{"0.0.0.0/0"}) ||
		f.Network != "net" || f.NetworkID != netID || f.Project != "p1" || f.Disabled != nil || f.CreatedAt.IsZero() {
		t.Errorf("defaults: %+v", f)
	}

	tagged, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{
		Name: "tagged", Network: "net", Allowed: allowTCP(), SourceTags: []string{"web"}, Priority: ptr(0),
	})
	if err != nil || len(tagged.SourceRanges) != 0 || tagged.Priority != 0 {
		t.Errorf("rule with a source tag and priority 0: %+v (%v)", tagged, err)
	}

	out, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{
		Name: "out", Network: "net", Denied: allowTCP(), Direction: "EGRESS",
	})
	if err != nil || len(out.SourceRanges) != 0 {
		t.Errorf("egress rule: %+v (%v)", out, err)
	}

	if _, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "nonet", Allowed: allowTCP()}); !cerrors.IsNotFound(err) {
		t.Errorf("no network in a project without a default one: %v, want NotFound", err)
	}

	m.CreateDefaultNetwork(ctx, "p1")

	if f, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "nonet", Allowed: allowTCP()}); err != nil || f.Network != "default" {
		t.Errorf("no network: %+v (%v), want default", f, err)
	}
}

func TestFirewallRefused(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		name string
		cfg  driver.GCPFirewallConfig
		code cerrors.Code
	}{
		{"no rules", driver.GCPFirewallConfig{Name: "x", Network: "net"}, cerrors.InvalidArgument},
		{"allowed and denied", driver.GCPFirewallConfig{Name: "x", Network: "net", Allowed: allowTCP(), Denied: allowTCP()}, cerrors.InvalidArgument},
		{"priority below 0", driver.GCPFirewallConfig{Name: "x", Network: "net", Allowed: allowTCP(), Priority: ptr(-1)}, cerrors.InvalidArgument},
		{"priority above 65535", driver.GCPFirewallConfig{Name: "x", Network: "net", Allowed: allowTCP(), Priority: ptr(65536)}, cerrors.InvalidArgument},
		{"direction", driver.GCPFirewallConfig{Name: "x", Network: "net", Allowed: allowTCP(), Direction: "UP"}, cerrors.InvalidArgument},
		{"missing network", driver.GCPFirewallConfig{Name: "x", Network: "ghost", Allowed: allowTCP()}, cerrors.NotFound},
		{"no name", driver.GCPFirewallConfig{Network: "net", Allowed: allowTCP()}, cerrors.InvalidArgument},
		{"duplicate", driver.GCPFirewallConfig{Name: "fw", Network: "net", Allowed: allowTCP()}, cerrors.AlreadyExists},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newFirewallMock(t)
			if _, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "fw", Network: "net", Allowed: allowTCP("22")}); err != nil {
				t.Fatal(err)
			}

			if _, err := m.InsertGCPFirewall(ctx, &tt.cfg); cerrors.GetCode(err) != tt.code {
				t.Errorf("insert: %v, want %v", err, tt.code)
			}

			if tt.cfg.Name == "x" {
				if _, err := m.UpdateGCPFirewall(ctx, "fw", &tt.cfg); cerrors.GetCode(err) != tt.code {
					t.Errorf("update: %v, want %v", err, tt.code)
				}
			}

			all, err := m.ListGCPFirewalls(ctx)
			if err != nil || len(all) != 1 || !slices.Equal(all[0].Allowed[0].Ports, []string{"22"}) {
				t.Errorf("rules after the refused calls: %+v (%v)", all, err)
			}
		})
	}
}

func TestFirewallPatchAndUpdate(t *testing.T) {
	ctx := context.Background()
	m, netID := newFirewallMock(t)

	ports := allowTCP("22")

	first, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{
		Name: "fw", Network: "net", Allowed: ports, Description: ptr("d"), TargetTags: []string{"web"}, Priority: ptr(10),
		Disabled: ptr(true), LogConfig: &driver.GCPFirewallLogConfig{Enable: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	ports[0].Ports[0] = "changed"
	first.Allowed[0].Ports[0] = "changed"

	got, err := m.PatchGCPFirewall(ctx, "fw", &driver.GCPFirewallConfig{SourceRanges: []string{"10.0.0.0/8"}, Disabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}

	if got.Description != "d" || got.Priority != 10 || got.Allowed[0].Ports[0] != "22" || *got.Disabled || !got.LogConfig.Enable ||
		!slices.Equal(got.SourceRanges, []string{"10.0.0.0/8"}) || !slices.Equal(got.TargetTags, []string{"web"}) {
		t.Errorf("patch: %+v", got)
	}

	got, err = m.UpdateGCPFirewall(ctx, "fw", &driver.GCPFirewallConfig{Allowed: allowTCP()})
	if err != nil {
		t.Fatal(err)
	}

	if got.Description != "" || got.Priority != 1000 || len(got.Allowed) != 1 || len(got.Allowed[0].Ports) != 0 || got.LogConfig != nil ||
		len(got.TargetTags) != 0 || got.NetworkID != netID || got.ID != first.ID || !got.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("update: %+v", got)
	}

	if err := m.DeleteGCPFirewall(ctx, "fw"); err != nil {
		t.Fatal(err)
	}

	_, getErr := m.GetGCPFirewall(ctx, "fw")
	_, patchErr := m.PatchGCPFirewall(ctx, "fw", &driver.GCPFirewallConfig{})

	for op, err := range map[string]error{"get": getErr, "patch": patchErr, "delete": m.DeleteGCPFirewall(ctx, "fw")} {
		if !cerrors.IsNotFound(err) {
			t.Errorf("%s after the delete: %v, want NotFound", op, err)
		}
	}
}

// TestFirewallProjectsAndRestore keeps the rules of two projects apart, also
// after a restore, and lets a rule block the delete of its network.
func TestFirewallProjectsAndRestore(t *testing.T) {
	ctx := context.Background()
	m, netID := newFirewallMock(t)

	if _, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "fw", Network: "net", Allowed: allowTCP("22")}); err != nil {
		t.Fatal(err)
	}

	saved, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions(config.WithProjectID("p1")))
	if err := dst.Restore(ctx, saved); err != nil {
		t.Fatal(err)
	}

	want, _ := m.GetGCPFirewall(ctx, "fw")

	got, err := dst.GetGCPFirewall(ctx, "fw")
	if err != nil || got.ID != want.ID || got.NetworkID != netID || !slices.Equal(got.Allowed[0].Ports, []string{"22"}) {
		t.Fatalf("restored rule %+v (%v), want %+v", got, err, want)
	}

	if _, err := dst.GetGCPFirewall(scope.WithProject(ctx, "p2"), "fw"); !cerrors.IsNotFound(err) {
		t.Errorf("rule in another project: %v, want NotFound", err)
	}

	if err := dst.DeleteVPC(ctx, netID); cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Errorf("delete a network with a rule: %v, want FailedPrecondition", err)
	}

	if err := dst.DeleteGCPFirewall(ctx, "fw"); err != nil {
		t.Fatal(err)
	}

	if err := dst.DeleteVPC(ctx, netID); err != nil {
		t.Errorf("delete the network: %v", err)
	}
}

// TestFirewallRacesNetworkDelete never leaves a rule on a deleted network.
func TestFirewallRacesNetworkDelete(t *testing.T) {
	ctx := context.Background()

	for range 200 {
		m, netID := newFirewallMock(t)

		var (
			wg             sync.WaitGroup
			insErr, delErr error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			_, insErr = m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{Name: "fw", Network: "net", Allowed: allowTCP()})
		}()

		go func() {
			defer wg.Done()

			delErr = m.DeleteVPC(ctx, netID)
		}()

		wg.Wait()

		if (insErr == nil) == (delErr == nil) {
			t.Fatalf("insert: %v, network delete: %v; want exactly one to succeed", insErr, delErr)
		}
	}
}

// TestFirewallRangesPortsAndFixedFields covers what InsertGCPFirewall and the
// writes of a stored rule refuse.
func TestFirewallRangesPortsAndFixedFields(t *testing.T) {
	ctx := context.Background()
	m, _ := newFirewallMock(t)

	insert := func(name string, source []string, ports ...string) error {
		_, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{
			Name: name, Network: "global/networks/net", Allowed: allowTCP(ports...), SourceRanges: source,
		})

		return err
	}

	// A single address is a range of one; a range with host bits is not.
	for name, ip := range map[string]string{"ip": "203.0.113.7", "ip6": "2001:db8::1"} {
		if err := insert(name, []string{ip}, "22", "80-90"); err != nil {
			t.Fatalf("bare address %s: %v", ip, err)
		}
	}

	wantRefusal(t, insert("mixed", []string{"203.0.113.7", "2001:db8::1"}), "IPv4 or IPv6 ranges, but not both")

	_, err := m.InsertGCPFirewall(ctx, &driver.GCPFirewallConfig{
		Name: "both", Network: "global/networks/net", Allowed: allowTCP(),
		SourceTags: []string{"t"}, TargetServiceAccounts: []string{"a@b.c"},
	})
	wantRefusal(t, err, "Network tags and service accounts cannot be used")

	_, err = m.PatchGCPFirewall(ctx, "ip", &driver.GCPFirewallConfig{Denied: allowTCP(), ClearFields: []string{"allowed"}})
	wantRefusal(t, err, "The action of a firewall rule cannot be changed.")

	wantRefusal(t, insert("host", []string{"127.0.0.1/24"}, "22"), "Must be a valid IPV4 CIDR address range.")
	wantRefusal(t, insert("word", []string{"x"}, "22"), "resource.sourceRanges[0]': 'x'. Must be a CIDR range.")
	wantRefusal(t, insert("port", nil, "90-80"), "resource.allowed[0].ports[0]")

	namedNetwork(t, m, "other")

	_, err = m.PatchGCPFirewall(ctx, "ip", &driver.GCPFirewallConfig{Network: "global/networks/other"})
	wantRefusal(t, err, "The network of a firewall rule cannot be changed.")

	_, err = m.UpdateGCPFirewall(ctx, "ip", &driver.GCPFirewallConfig{Direction: "EGRESS", Allowed: allowTCP("22")})
	wantRefusal(t, err, "The direction of a firewall rule cannot be changed.")

	f, err := m.PatchGCPFirewall(ctx, "ip", &driver.GCPFirewallConfig{Priority: ptr(5), Description: ptr("d")})
	requireNoError(t, err)

	f, err = m.PatchGCPFirewall(ctx, "ip", &driver.GCPFirewallConfig{ClearFields: []string{"priority", "description", "network"}})
	requireNoError(t, err)

	if f.Priority != 1000 || f.Description != "" || f.Network != "net" {
		t.Errorf("after null fields: %+v", f)
	}
}
