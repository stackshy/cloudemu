package sql

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func group(rg string) scope.Scope { return scope.Scope{Subscription: "s1", ResourceGroup: rg} }

func armCode(err error) string {
	var ae *rdsdriver.AzureServerError
	if errors.As(err, &ae) {
		return ae.ARMCode()
	}

	return ""
}

func TestServerNameTakenByAnotherGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", EngineVersion: "12.0", Scope: group("rg1")})
	requireNoError(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", Scope: group("rg2")})
	if !cerrors.IsAlreadyExists(err) || armCode(err) != "NameAlreadyExists" {
		t.Errorf("create in rg2 = %v, want NameAlreadyExists", err)
	}

	// The owning group sees a plain conflict, which its PUT turns into an update.
	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", Scope: group("RG1")})
	if !cerrors.IsAlreadyExists(err) || armCode(err) != "" {
		t.Errorf("create in rg1 = %v, want a plain AlreadyExists", err)
	}

	in := rdsdriver.ModifyInstanceInput{EngineVersion: "changed"}
	if _, err = m.ModifyClusterInScope(ctx, "srv", group("rg2"), in); !cerrors.IsNotFound(err) {
		t.Errorf("modify from rg2 = %v, want NotFound", err)
	}

	if err = m.DeleteClusterInScope(ctx, "srv", group("rg2")); !cerrors.IsNotFound(err) {
		t.Errorf("delete from rg2 = %v, want NotFound", err)
	}

	got, err := m.DescribeClusters(ctx, []string{"srv"})
	requireNoError(t, err)
	assertEqual(t, "12.0", got[0].EngineVersion)

	_, err = m.ModifyClusterInScope(ctx, "srv", group("RG1"), in)
	requireNoError(t, err)
	requireNoError(t, m.DeleteClusterInScope(ctx, "srv", group("rg1")))
}

func TestManagedInstanceNameTakenByAnotherGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	cfg := rdsdriver.ManagedInstanceConfig{Name: "mi", SubnetID: subnetIn("net"), Scope: group("rg1")}

	_, err := m.CreateManagedInstance(ctx, cfg)
	requireNoError(t, err)

	cfg.Scope = group("rg2")

	if _, err = m.CreateManagedInstance(ctx, cfg); armCode(err) != "NameAlreadyExists" {
		t.Errorf("create in rg2 = %v, want NameAlreadyExists", err)
	}

	if _, err = m.UpdateManagedInstance(ctx, cfg); !cerrors.IsNotFound(err) {
		t.Errorf("update from rg2 = %v, want NotFound", err)
	}

	if err = m.DeleteManagedInstanceInScope(ctx, "mi", group("rg2")); !cerrors.IsNotFound(err) {
		t.Errorf("delete from rg2 = %v, want NotFound", err)
	}

	requireNoError(t, m.DeleteManagedInstanceInScope(ctx, "mi", group("rg1")))
}

func TestCheckServerName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "taken"})
	requireNoError(t, err)

	for name, want := range map[string]string{
		"free": "", "a": "", "taken": "AlreadyExists", "Upper": "Invalid", "has.dot": "Invalid", "has_under": "Invalid",
		"-lead": "Invalid", "trail-": "Invalid", "": "Invalid", strings.Repeat("a", 63): "", strings.Repeat("a", 64): "Invalid",
	} {
		res, err := m.CheckServerName(ctx, name)
		requireNoError(t, err)

		if res.Reason != want || res.Available != (want == "") {
			t.Errorf("CheckServerName(%q) = %+v, want reason %q", name, res, want)
		}
	}

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "Bad_Name"}); armCode(err) != "InvalidServerName" {
		t.Errorf("create Bad_Name = %v, want InvalidServerName", err)
	}
}

// TestConcurrentCreatesHaveOneOwner races creates of one name from many groups:
// exactly one wins and every other sees the name as taken.
func TestConcurrentCreatesHaveOneOwner(t *testing.T) {
	const n = 32

	ctx := context.Background()
	m := newTestMock()

	var (
		wg   sync.WaitGroup
		wins atomic.Int32
	)

	for i := range n {
		wg.Go(func() {
			rg := "rg" + strings.Repeat("x", i+1)

			_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv", Scope: group(rg)})
			if err == nil {
				wins.Add(1)
			} else if armCode(err) != "NameAlreadyExists" {
				t.Errorf("%s: %v", rg, err)
			}
		})
	}

	wg.Wait()
	assertEqual(t, int32(1), wins.Load())
}

// A server from an older snapshot keeps a name that a new server cannot take.
func TestOldServerNameStillUpdates(t *testing.T) {
	m := newTestMock()
	m.clusters.Set("OldName", rdsdriver.Cluster{ID: "OldName"})

	_, err := m.CreateCluster(context.Background(), rdsdriver.ClusterConfig{ID: "OldName"})
	if !cerrors.IsAlreadyExists(err) {
		t.Errorf("create on an existing server = %v, want AlreadyExists", err)
	}
}
