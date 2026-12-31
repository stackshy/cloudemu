package emr

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func strp(s string) *string { return &s }

func i32p(v int32) *int32 { return &v }

func tickRig() (*Mock, *cloudwatch.Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"),
	)
	cw := cloudwatch.New(opts)
	m := New(opts)
	m.SetMonitoring(cw)

	return m, cw, fc
}

func metricSumAndCount(
	t *testing.T, cw *cloudwatch.Mock, clusterID, name string, end time.Time,
) (sum float64, count int) {
	t.Helper()

	ctx := context.Background()
	dims := map[string]string{"JobFlowId": clusterID}

	resAvg, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "AWS/ElasticMapReduce", MetricName: name, Dimensions: dims,
		StartTime: end.Add(-time.Hour), EndTime: end.Add(time.Minute), Period: 300, Stat: "Average",
	})
	if err != nil {
		t.Fatalf("GetMetricData(%s, Average): %v", name, err)
	}

	resCnt, err := cw.GetMetricData(ctx, mondriver.GetMetricInput{
		Namespace: "AWS/ElasticMapReduce", MetricName: name, Dimensions: dims,
		StartTime: end.Add(-time.Hour), EndTime: end.Add(time.Minute), Period: 300, Stat: "SampleCount",
	})
	if err != nil {
		t.Fatalf("GetMetricData(%s, SampleCount): %v", name, err)
	}

	for _, v := range resCnt.Values {
		count += int(v)
	}

	if len(resAvg.Values) > 0 {
		sum = resAvg.Values[len(resAvg.Values)-1]
	}

	return sum, count
}

func TestTickPublishesAtFiveMinutePeriod(t *testing.T) {
	m, cw, fc := tickRig()

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: strp("metrics-cluster"),
		Instances: &driver.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: ptrBool(true),
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: strp("Master"), InstanceRole: "MASTER", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
				{Name: strp("Core"), InstanceRole: "CORE", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(2)},
				{Name: strp("Task"), InstanceRole: "TASK", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
			},
		},
		Steps: []driver.StepConfig{{Name: strp("done"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("app.jar")}}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("first Tick must publish metrics")
	}

	fc.Advance(4*time.Minute + 59*time.Second)

	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick before 5-minute period must not publish")
	}

	fc.Advance(time.Second)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick at 5-minute boundary must publish")
	}

	want := map[string]float64{
		"IsIdle":             1,
		"AppsPending":        0,
		"AppsRunning":        0,
		"AppsCompleted":      1,
		"ContainerAllocated": 0,
		"ContainerPending":   0,
		"CoreNodesRunning":   2,
		"CoreNodesPending":   0,
	}
	for metric, wantVal := range want {
		val, count := metricSumAndCount(t, cw, c.ID, metric, fc.Now())
		if count != 2 || val != wantVal {
			t.Fatalf("%s = (val=%v, count=%d), want (val=%v, count=2)", metric, val, count, wantVal)
		}
	}

	for _, absent := range []string{"TotalNodesRunning", "TotalNodesRequested", "TaskNodesRunning"} {
		_, count := metricSumAndCount(t, cw, c.ID, absent, fc.Now())
		if count != 0 {
			t.Fatalf("%s must not be emitted without auto-termination policy (got %d)", absent, count)
		}
	}
}

func TestTickDerivedValuesAndGroupPresence(t *testing.T) {
	m, cw, fc := tickRig()

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: strp("master-only"),
		Instances: &driver.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: ptrBool(true),
			InstanceCount:               i32p(1),
			MasterInstanceType:          strp("m5.xlarge"),
		},
		Steps: []driver.StepConfig{
			{Name: strp("s1"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("a.jar")}},
			{Name: strp("s2"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("b.jar")}},
			{Name: strp("s3"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("c.jar")}},
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	// Simulate active RUNNING and PENDING steps directly on stored cluster state.
	m.mu.Lock()
	stored, _ := m.clusters.Get(c.ID)
	stored.Steps[0].State = stepRunning
	stored.Steps[1].State = stepPending
	m.mu.Unlock()

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick must publish for live cluster")
	}

	want := map[string]float64{
		"IsIdle":             0,
		"AppsRunning":        1,
		"AppsPending":        1,
		"AppsCompleted":      1,
		"ContainerAllocated": 1,
		"ContainerPending":   1,
	}
	for metric, wantVal := range want {
		val, count := metricSumAndCount(t, cw, c.ID, metric, fc.Now())
		if count != 1 || val != wantVal {
			t.Fatalf("%s = (val=%v, count=%d), want (val=%v, count=1)", metric, val, count, wantVal)
		}
	}

	for _, absent := range []string{"CoreNodesRunning", "CoreNodesPending", "TaskNodesRunning", "TotalNodesRunning", "TotalNodesRequested"} {
		_, count := metricSumAndCount(t, cw, c.ID, absent, fc.Now())
		if count != 0 {
			t.Fatalf("%s must not be emitted when condition is unmet (got %d)", absent, count)
		}
	}
}

func TestTickSkipsTerminatedAndNoMonitoring(t *testing.T) {
	mNoMon := New(config.NewOptions())
	if mNoMon.Tick(context.Background(), time.Now()) {
		t.Fatal("Tick without monitoring must be a no-op")
	}

	m, _, fc := tickRig()
	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:      strp("term"),
		Instances: &driver.JobFlowInstancesConfig{InstanceCount: i32p(1), MasterInstanceType: strp("m5.xlarge")},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("first Tick must publish")
	}

	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatalf("TerminateJobFlows: %v", err)
	}

	fc.Advance(5 * time.Minute)

	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("terminated cluster must not publish")
	}

	m.sampleMu.Lock()
	defer m.sampleMu.Unlock()

	if len(m.lastSample) != 0 {
		t.Fatalf("lastSample not pruned for terminated cluster: %v", m.lastSample)
	}
}

func TestTickOmitsHadoop1MetricsForReleaseLabelCluster(t *testing.T) {
	m, cw, fc := tickRig()

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:         strp("yarn-cluster"),
		ReleaseLabel: strp("emr-7.1.0"),
		Instances: &driver.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: ptrBool(true),
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: strp("Master"), InstanceRole: "MASTER", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
				{Name: strp("Core"), InstanceRole: "CORE", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(2)},
				{Name: strp("Task"), InstanceRole: "TASK", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
			},
		},
		Steps: []driver.StepConfig{{Name: strp("s1"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("app.jar")}}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	m.mu.Lock()
	stored, _ := m.clusters.Get(c.ID)
	stored.Steps[0].State = stepRunning
	m.mu.Unlock()

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick must publish metrics")
	}

	for metric, wantVal := range map[string]float64{"AppsRunning": 1} {
		val, count := metricSumAndCount(t, cw, c.ID, metric, fc.Now())
		if count != 1 || val != wantVal {
			t.Fatalf("%s = (val=%v, count=%d), want (val=%v, count=1)", metric, val, count, wantVal)
		}
	}

	for _, hadoop1Only := range []string{"JobsRunning", "TaskNodesPending", "TaskNodesRunning"} {
		_, count := metricSumAndCount(t, cw, c.ID, hadoop1Only, fc.Now())
		if count != 0 {
			t.Fatalf("%s is a Hadoop 1 metric and must not be emitted for release-label clusters (got %d)", hadoop1Only, count)
		}
	}

	for _, capacityOnly := range []string{"TotalNodesRunning", "TotalNodesRequested"} {
		_, count := metricSumAndCount(t, cw, c.ID, capacityOnly, fc.Now())
		if count != 0 {
			t.Fatalf("%s must not be emitted without auto-termination policy (got %d)", capacityOnly, count)
		}
	}
}

func TestTickEmitsTotalNodesOnlyWithAutoTermination(t *testing.T) {
	m, cw, fc := tickRig()

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:         strp("auto-term-metrics"),
		ReleaseLabel: strp("emr-7.1.0"),
		Instances: &driver.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: ptrBool(true),
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: strp("Master"), InstanceRole: "MASTER", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
				{Name: strp("Core"), InstanceRole: "CORE", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(2)},
			},
		},
		AutoTerminationPolicy: &driver.AutoTerminationPolicy{IdleTimeout: ptrInt64(600)},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick must publish metrics")
	}

	for metric, wantVal := range map[string]float64{"TotalNodesRunning": 3, "TotalNodesRequested": 3} {
		val, count := metricSumAndCount(t, cw, c.ID, metric, fc.Now())
		if count != 1 || val != wantVal {
			t.Fatalf("%s = (val=%v, count=%d), want (val=%v, count=1)", metric, val, count, wantVal)
		}
	}

	if err := m.RemoveAutoTerminationPolicy(t.Context(), c.ID); err != nil {
		t.Fatalf("RemoveAutoTerminationPolicy: %v", err)
	}

	fc.Advance(5 * time.Minute)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("Tick must still publish base cluster metrics after policy removal")
	}

	for _, metric := range []string{"TotalNodesRunning", "TotalNodesRequested"} {
		_, count := metricSumAndCount(t, cw, c.ID, metric, fc.Now())
		if count != 1 {
			t.Fatalf("%s count = %d after RemoveAutoTerminationPolicy, want 1 (no new sample)", metric, count)
		}
	}
}
