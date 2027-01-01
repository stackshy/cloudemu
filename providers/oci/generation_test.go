package oci_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/oci"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestGenerationChangesOnEveryWrite writes to the metric store of Monitoring
// and to the rows of a NoSQL table, a restored one too.
// TestGuardVersionedGenerationTracksEveryChange in persist calls every method of
// every such service.
func TestGenerationChangesOnEveryWrite(t *testing.T) {
	p, ctx := oci.New(), t.Context()

	data := []mondriver.MetricDatum{{Namespace: "ns", MetricName: "m", Value: 1, Timestamp: time.Now()}}

	err := snapshottest.MovesOnWrites(p.Monitoring,
		snapshottest.Call{Name: "PostMetricData", Do: func() error { return p.Monitoring.PostMetricData(ctx, "ocid1.compartment.oc1..c", "", data) }},
		snapshottest.Call{Name: "ListMetrics", Read: true, Do: func() error {
			_, err := p.Monitoring.ListMetrics(ctx, "ns")

			return err
		}},
	)
	if err != nil {
		t.Error(err)
	}

	putItem := func(p *oci.Provider) snapshottest.Call {
		return snapshottest.Call{Name: "PutItem", Do: func() error { return p.NoSQL.PutItem(ctx, "t", map[string]any{"id": "1"}) }}
	}

	err = snapshottest.MovesOnWrites(p.NoSQL,
		snapshottest.Call{Name: "CreateTable", Do: func() error {
			return p.NoSQL.CreateTable(ctx, dbdriver.TableConfig{Name: "t", PartitionKey: "id"})
		}},
		putItem(p),
		snapshottest.Call{Name: "GetItem", Read: true, Do: func() error {
			_, err := p.NoSQL.GetItem(ctx, "t", map[string]any{"id": "1"})

			return err
		}},
	)
	if err != nil {
		t.Error(err)
	}

	seg, err := snapshottest.Take(ctx, p.NoSQL, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := oci.New()
	if err := restored.NoSQL.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	if err := snapshottest.MovesOnWrites(restored.NoSQL, putItem(restored)); err != nil {
		t.Errorf("restored: %v", err)
	}
}
