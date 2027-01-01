package loadbalancer

import (
	"context"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// TestOpaqueResourceReadsDoNotAlias runs readers against writers; the race
// detector fails it if a read shares the stored body.
func TestOpaqueResourceReadsDoNotAlias(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	err := m.PutGCPResource(ctx, driver.GCPResource{
		Collection: collHealthChecks, Scope: scopeGlobal, Name: "hc", Body: map[string]any{fieldType: protoTCP},
	})
	requireNoError(t, err)

	var wg sync.WaitGroup

	for range 4 {
		wg.Add(2)

		go func() {
			defer wg.Done()

			_ = m.UpdateGCPResource(ctx, collHealthChecks, scopeGlobal, "hc", func(res *driver.GCPResource) {
				res.Body["tcpHealthCheck"].(map[string]any)["port"] = 8080
			})
		}()

		go func() {
			defer wg.Done()

			res, err := m.GetGCPResource(ctx, collHealthChecks, scopeGlobal, "hc")
			if err == nil {
				res.Body["tcpHealthCheck"].(map[string]any)["port"] = 1
			}
		}()
	}

	wg.Wait()
}

func TestRejectedUpdateLeavesResourceUnchanged(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.PutGCPResource(ctx, driver.GCPResource{
		Collection: collHealthChecks, Scope: scopeGlobal, Name: "hc", Body: map[string]any{fieldType: protoTCP},
	}))

	err := m.UpdateGCPResource(ctx, collHealthChecks, scopeGlobal, "hc", func(res *driver.GCPResource) {
		res.Body[fieldType] = "BOGUS"
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("err = %v, want InvalidArgument", err)
	}

	res, err := m.GetGCPResource(ctx, collHealthChecks, scopeGlobal, "hc")
	requireNoError(t, err)

	if res.Body[fieldType] != protoTCP {
		t.Errorf("type = %v after rejected update", res.Body[fieldType])
	}
}

func TestSecurityPolicyAndEndpointsSurviveSnapshot(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collSecurityPolicies, Scope: scopeGlobal, Name: "p"}))
	requireNoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collNEGs, Scope: "us-central1-a", Name: "n"}))
	requireNoError(t, m.AttachGCPNetworkEndpoints(ctx, "us-central1-a", "n", []map[string]any{{"ipAddress": "10.0.0.1"}}))

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, raw))

	rule, err := restored.GetGCPSecurityPolicyRule(ctx, scopeGlobal, "p", defaultRulePriority)
	requireNoError(t, err)

	if rule["action"] != "allow" {
		t.Errorf("default rule = %v", rule)
	}

	endpoints, err := restored.ListGCPNetworkEndpoints(ctx, "us-central1-a", "n")
	requireNoError(t, err)

	if len(endpoints) != 1 {
		t.Errorf("endpoints = %v", endpoints)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// The nested private key is dropped at insert.
func TestInsertDropsNestedPrivateKey(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	requireNoError(t, m.PutGCPResource(ctx, driver.GCPResource{
		Collection: collSSLCertificates, Scope: scopeGlobal, Name: "c",
		Body: map[string]any{"selfManaged": map[string]any{"certificate": "x", "privateKey": "secret"}},
	}))

	res, err := m.GetGCPResource(ctx, collSSLCertificates, scopeGlobal, "c")
	requireNoError(t, err)

	if self, _ := res.Body["selfManaged"].(map[string]any); self["privateKey"] != nil {
		t.Errorf("private key stored: %v", self)
	}
}
