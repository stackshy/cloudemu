package vpc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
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

// TestPutGCPNetResourceUsesClock: a new resource and a reserved address get
// the provider clock's creationTimestamp; a replace keeps the first one.
func TestPutGCPNetResourceUsesClock(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2024, 9, 10, 11, 12, 13, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk), config.WithProjectID(tProject)))
	key := regional(ColRouters, "rt")

	requireNoError(t, m.PutGCPNetResource(ctx, key, json.RawMessage(`{"name":"rt","creationTimestamp":"1999-01-01T00:00:00Z"}`)))

	clk.Advance(time.Hour)
	requireNoError(t, m.PutGCPNetResource(ctx, key, json.RawMessage(`{"name":"rt","description":"v2"}`)))

	res, err := m.GetGCPNetResource(ctx, key)
	requireNoError(t, err)

	if got := createdOf(t, res.Body); got != "2024-09-10T11:12:13Z" {
		t.Errorf("router creationTimestamp = %q, want the first insert's clock time", got)
	}

	requireNoError(t, m.InsertGCPAddress(ctx, driver.GCPAddress{
		Project: tProject, Scope: "global", Name: "a", Body: json.RawMessage(`{"name":"a"}`),
	}))

	addr, err := m.GetGCPAddress(ctx, tProject, "global", "a")
	requireNoError(t, err)

	if got := createdOf(t, addr.Body); got != "2024-09-10T12:12:13Z" {
		t.Errorf("address creationTimestamp = %q, want the provider clock", got)
	}
}

func createdOf(t *testing.T, body json.RawMessage) string {
	t.Helper()

	var obj struct {
		CreationTimestamp string `json:"creationTimestamp"`
	}

	requireNoError(t, json.Unmarshal(body, &obj))

	return obj.CreationTimestamp
}
