package vpc

import (
	"context"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestNetResourcesSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	key := driver.GCPNetKey{
		Collection: ColExternalGateways, Project: "p", Scope: driver.GCPScopeGlobal, Name: "peer",
	}

	_, err := src.CreateGCPNetResource(ctx, key,
		json.RawMessage(`{"interfaces":[{"id":0,"ipAddress":"198.51.100.1"}]}`))
	requireNoError(t, err)

	data, err := src.Snapshot(ctx, false)
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	got, err := dst.GetGCPNetResource(ctx, key)
	requireNoError(t, err)

	if got.ID == "" {
		t.Error("restored resource lost its id")
	}
}

func TestNetResourceRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	policy := driver.GCPNetKey{
		Collection: ColFirewallPolicies, Project: "p", Scope: driver.GCPScopeGlobal, Name: "pol",
	}

	_, err := m.CreateGCPNetResource(ctx, policy, json.RawMessage(`{}`))
	requireNoError(t, err)

	ref := driver.GCPPolicyRuleRef{Policy: policy, Priority: firstDefaultPriority}
	if err := m.RemoveGCPPolicyRule(ctx, ref); !cerrors.IsInvalidArgument(err) {
		t.Errorf("remove predefined rule = %v, want InvalidArgument", err)
	}

	if _, err := m.PatchGCPNetResource(ctx, policy, json.RawMessage(`{"name":"pol","policyType":"X"}`)); !cerrors.IsInvalidArgument(err) {
		t.Errorf("patch immutable field = %v, want InvalidArgument", err)
	}

	bad := driver.GCPNetKey{Collection: ColVPNTunnels, Project: "p", Scope: "us-central1", Name: "t"}
	if _, err := m.CreateGCPNetResource(ctx, bad, json.RawMessage(`{}`)); !cerrors.IsInvalidArgument(err) {
		t.Errorf("tunnel with no secret = %v, want InvalidArgument", err)
	}

	bad.Scope = driver.GCPScopeGlobal
	if _, err := m.CreateGCPNetResource(ctx, bad, json.RawMessage(`{}`)); !cerrors.IsInvalidArgument(err) {
		t.Errorf("global tunnel = %v, want InvalidArgument", err)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
