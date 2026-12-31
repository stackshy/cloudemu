package rds

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func tickRig() (*Mock, *cloudwatch.Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))
	cw := cloudwatch.New(opts)
	m := New(opts)
	m.SetMonitoring(cw)

	return m, cw, fc
}

func cpuPoints(t *testing.T, cw *cloudwatch.Mock, id string, end time.Time) int {
	t.Helper()

	res, err := cw.GetMetricData(context.Background(), mondriver.GetMetricInput{
		Namespace: "AWS/RDS", MetricName: "CPUUtilization",
		Dimensions: map[string]string{"DBInstanceIdentifier": id},
		StartTime:  end.Add(-24 * time.Hour), EndTime: end.Add(time.Minute), Period: 60, Stat: "SampleCount",
	})
	requireNoError(t, err)

	n := 0
	for _, v := range res.Values {
		n += int(v)
	}

	return n
}

func TestTickPublishesOncePerMinute(t *testing.T) {
	ctx := context.Background()
	m, cw, fc := tickRig()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql"})
	requireNoError(t, err)

	// The lifecycle emission counts as the sample: Tick at the same instant adds nothing.
	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick right after create must not double-count")
	}

	assertEqual(t, 1, cpuPoints(t, cw, "db1", fc.Now()))

	fc.Advance(30 * time.Second)

	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick within a minute must not publish")
	}

	fc.Advance(30 * time.Second)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick a minute later must publish")
	}

	for i := 0; i < 3; i++ {
		fc.Advance(time.Minute)
		m.Tick(context.Background(), fc.Now())
	}

	assertEqual(t, 5, cpuPoints(t, cw, "db1", fc.Now()))
}

func TestTickSkipsStoppedAndDeleted(t *testing.T) {
	ctx := context.Background()
	m, cw, fc := tickRig()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "postgres"})
	requireNoError(t, err)
	requireNoError(t, m.StopInstance(ctx, "db1"))

	fc.Advance(5 * time.Minute)

	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("stopped instance must not publish")
	}

	requireNoError(t, m.StartInstance(ctx, "db1"))
	fc.Advance(time.Minute)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("started instance must publish")
	}

	requireNoError(t, m.DeleteInstance(ctx, "db1"))
	fc.Advance(time.Minute)

	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("deleted instance must not publish")
	}

	m.sampleMu.Lock()
	defer m.sampleMu.Unlock()

	if len(m.lastSample) != 0 {
		t.Fatalf("lastSample not pruned: %v", m.lastSample)
	}

	_ = cw
}

func TestTickNoMonitoring(t *testing.T) {
	m := newTestMock()
	if m.Tick(context.Background(), time.Now()) {
		t.Fatal("Tick without monitoring must be a no-op")
	}
}
