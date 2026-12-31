package kusto

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// TestKustoTableSnapshot proves the tables a client created survive a
// snapshot into a fresh provider, with the clusters and databases.
func TestKustoTableSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	r := ref("rg", "adx")
	capacity := int32(2)

	want := mustCluster(t, src, r, driver.ClusterInput{
		Tags: map[string]string{"env": "dev"}, SKU: &driver.SKU{Name: "Standard_E2a_v4", Capacity: &capacity},
	})
	mustDatabase(t, src, r, "db")
	mustRun(t, src, ".create table Events (id:long, ts:datetime)")

	if err := src.StopCluster(ctx, r); err != nil {
		t.Fatal(err)
	}

	want.State = driver.StateStopped

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst, _ := newTestMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got, err := dst.GetCluster(ctx, r); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("restored cluster = %+v, %v, want %+v", got, err, want)
	}

	if _, err := dst.GetDatabase(ctx, r, "db"); err != nil {
		t.Errorf("restored database: %v", err)
	}

	if got := mustRun(t, dst, ".show table Events cslschema")[0].Rows[0][1]; got != "id:long,ts:datetime" {
		t.Errorf("restored table schema = %v", got)
	}

	// The restored state takes new children.
	mustDatabase(t, dst, r, "db2")
	mustRun(t, dst, ".create table More (id:long)")
}

func TestRestoreOfNothingAndOfBadState(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	if err := m.Restore(ctx, snapshot.Segment{}); err != nil {
		t.Errorf("restore of an empty segment: %v", err)
	}

	for _, state := range []string{`[`, `{"clusters":[],"tables":{}}`, `{"clusters":{},"tables":[]}`} {
		if err := m.Restore(ctx, snapshot.Segment{State: []byte(state)}); err == nil {
			t.Errorf("restore of %s: want an error", state)
		}
	}
}
