package redshift

import (
	"context"
	"testing"

	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// cpuRecorder keeps the CPUUtilization samples it is sent.
type cpuRecorder struct {
	mondriver.Monitoring
	values []float64
}

func (c *cpuRecorder) PutMetricData(_ context.Context, data []mondriver.MetricDatum) error {
	for i := range data {
		if data[i].MetricName == "CPUUtilization" {
			c.values = append(c.values, data[i].Value)
		}
	}

	return nil
}

// Pause, resume and resize each publish a sample: zero while paused, the
// running value otherwise.
func TestMetricsOnPauseResumeResize(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NumberOfNodes: 2})
	requireNoError(t, err)

	rec := &cpuRecorder{}
	m.SetMonitoring(rec)

	check := func(step string, want float64) {
		t.Helper()

		if len(rec.values) != 1 || rec.values[0] != want {
			t.Fatalf("%s: CPU samples = %v, want [%v]", step, rec.values, want)
		}

		rec.values = nil
	}

	_, err = m.PauseCluster(ctx, "c1")
	requireNoError(t, err)
	check("pause", 0)

	_, err = m.ResumeCluster(ctx, "c1")
	requireNoError(t, err)
	check("resume", cpuUtilizationRunning)

	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{NumberOfNodes: 4})
	requireNoError(t, err)
	check("modify resize", cpuUtilizationRunning)

	_, err = m.ResizeCluster(ctx, rdbdriver.RedshiftResizeInput{ClusterID: "c1", NumberOfNodes: 3})
	requireNoError(t, err)
	check("elastic resize", cpuUtilizationRunning)

	// Repeating a stop changes nothing, so it publishes nothing.
	requireNoError(t, m.StopCluster(ctx, "c1"))
	check("stop", 0)
	requireNoError(t, m.StopCluster(ctx, "c1"))

	if len(rec.values) != 0 {
		t.Fatalf("repeated stop published %v", rec.values)
	}
}
