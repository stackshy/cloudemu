package emr_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

var testStart = time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)

func newMock(t *testing.T, async bool) (*emr.Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(testStart)

	return emr.New(&config.Options{
		AccountID: "123456789012", Region: "us-east-1", Clock: clock, AsyncSettle: async,
	}), clock
}

func steps(names ...string) []driver.StepConfig {
	out := make([]driver.StepConfig, 0, len(names))
	for _, n := range names {
		out = append(out, driver.StepConfig{Name: ptr(n), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: ptr("x.jar")}})
	}

	return out
}

func launch(t *testing.T, m *emr.Mock, keepAlive bool, st ...driver.StepConfig) *driver.Cluster {
	t.Helper()

	c, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name: ptr("c"), ReleaseLabel: ptr("emr-7.1.0"), Steps: st,
		Instances: &driver.JobFlowInstancesConfig{
			MasterInstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(3)), KeepJobFlowAliveWhenNoSteps: ptr(keepAlive),
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	return c
}

func describe(t *testing.T, m *emr.Mock, id string) *driver.Cluster {
	t.Helper()

	c, err := m.DescribeCluster(id)
	if err != nil {
		t.Fatalf("DescribeCluster: %v", err)
	}

	return c
}

func stepStates(t *testing.T, m *emr.Mock, id string) []string {
	t.Helper()

	list, err := m.ListSteps(id, driver.StepFilter{})
	if err != nil {
		t.Fatalf("ListSteps: %v", err)
	}

	out := make([]string, 0, len(list))
	for _, st := range list {
		out = append(out, st.State)
	}

	slices.Reverse(out) // oldest first

	return out
}

func wantStates(t *testing.T, m *emr.Mock, id, cluster string, want ...string) {
	t.Helper()

	if got := describe(t, m, id).State; got != cluster {
		t.Errorf("cluster state = %s, want %s", got, cluster)
	}

	if got := stepStates(t, m, id); !slices.Equal(got, want) {
		t.Errorf("step states = %v, want %v", got, want)
	}
}

func TestTransientClusterEndsAfterItsSteps(t *testing.T) {
	m, clock := newMock(t, false)

	// Termination protection does not stop a cluster from ending by itself.
	c, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name: ptr("c"), Steps: steps("a", "b"),
		Instances: &driver.JobFlowInstancesConfig{TerminationProtected: ptr(true), MasterInstanceType: ptr("m5.xlarge")},
	})
	if err != nil {
		t.Fatal(err)
	}

	if c.State != "RUNNING" {
		t.Errorf("state after RunJobFlow = %s, want RUNNING", c.State)
	}

	wantStates(t, m, c.ID, "RUNNING", "COMPLETED", "COMPLETED")
	clock.Advance(10 * time.Second)

	got := describe(t, m, c.ID)
	if got.State != "TERMINATED" || got.StateChangeCode != "ALL_STEPS_COMPLETED" || got.End == nil {
		t.Errorf("state %s, code %q, end %v", got.State, got.StateChangeCode, got.End)
	}

	idle := launch(t, m, false)
	if idle.State != "WAITING" {
		t.Errorf("transient cluster without steps = %s, want WAITING by default", idle.State)
	}

	if _, err := m.AddJobFlowSteps(idle.ID, steps("late")); err != nil {
		t.Fatal(err)
	}

	wantStates(t, m, idle.ID, "RUNNING", "COMPLETED")
	clock.Advance(10 * time.Second)
	wantStates(t, m, idle.ID, "TERMINATED", "COMPLETED")

	kept := launch(t, m, true, steps("a")...)
	wantStates(t, m, kept.ID, "WAITING", "COMPLETED")
}

func TestAsyncClusterWalksItsLifecycle(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, false, steps("a", "b")...)

	if c.State != "STARTING" || !c.Ready.IsZero() || c.MasterPublicDNS != "" {
		t.Fatalf("new cluster: %s ready=%v dns=%q", c.State, c.Ready, c.MasterPublicDNS)
	}

	groups, _ := m.ListInstanceGroups(c.ID)
	if groups[0].State != "PROVISIONING" || groups[0].Running != 0 || groups[0].Ready != nil {
		t.Errorf("group while starting: %+v", groups[0])
	}

	clock.Advance(time.Second)
	wantStates(t, m, c.ID, "BOOTSTRAPPING", "PENDING", "PENDING")

	clock.Advance(time.Second)
	wantStates(t, m, c.ID, "RUNNING", "RUNNING", "PENDING")

	groups, _ = m.ListInstanceGroups(c.ID)
	if groups[1].State != "RUNNING" || groups[1].Running != 2 {
		t.Errorf("group while running: %+v", groups[1])
	}

	clock.Advance(5 * time.Second)
	wantStates(t, m, c.ID, "RUNNING", "COMPLETED", "RUNNING")

	// Seen RUNNING at 2s, so it may end at 12s, when the second step does.
	clock.Advance(5 * time.Second)
	wantStates(t, m, c.ID, "TERMINATING", "COMPLETED", "COMPLETED")

	if _, err := m.AddJobFlowSteps(c.ID, steps("late")); err == nil {
		t.Error("terminating cluster accepted a step")
	}

	clock.Advance(time.Second)
	wantStates(t, m, c.ID, "TERMINATED", "COMPLETED", "COMPLETED")

	list, _ := m.ListSteps(c.ID, driver.StepFilter{})
	if got := list[0].Ended.Sub(*list[0].Started); got != 5*time.Second {
		t.Errorf("second step ran %v", got)
	}

	if want := testStart.Add(13 * time.Second); !describe(t, m, c.ID).End.Equal(want) {
		t.Errorf("end = %v, want %v", describe(t, m, c.ID).End, want)
	}

	insts, _ := m.ListInstances(c.ID, driver.InstanceFilter{})
	if len(insts) != 3 || insts[0].State != "TERMINATED" || insts[0].End == nil {
		t.Errorf("instances after termination: %d %+v", len(insts), insts[0])
	}
}

// A long gap between two calls plays the whole timeline: up at 2s, steps done at
// 12s, one minute RUNNING because nobody looked, one second TERMINATING.
func TestAsyncCatchesUpInOrder(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, false, steps("a", "b")...)

	clock.Advance(time.Hour)

	got := describe(t, m, c.ID)
	if got.State != "TERMINATED" || !got.End.Equal(testStart.Add(73*time.Second)) {
		t.Errorf("state %s end %v", got.State, got.End)
	}
}

func TestAsyncTransientWithoutStepsTerminates(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, false)
	kept := launch(t, m, true)

	clock.Advance(2 * time.Second)

	if got := describe(t, m, c.ID).State; got != "RUNNING" {
		t.Errorf("transient after bootstrapping: %s", got)
	}

	clock.Advance(11 * time.Second)

	if got := describe(t, m, c.ID); got.State != "TERMINATED" || got.StateChangeCode != "ALL_STEPS_COMPLETED" {
		t.Errorf("transient: %s %s", got.State, got.StateChangeCode)
	}

	if got := describe(t, m, kept.ID).State; got != "WAITING" {
		t.Errorf("keep-alive: %s", got)
	}
}

func TestStepConcurrencyAndModifyCluster(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true)
	clock.Advance(2 * time.Second)

	if _, err := m.AddJobFlowSteps(c.ID, steps("a", "b", "c")); err != nil {
		t.Fatal(err)
	}

	wantStates(t, m, c.ID, "RUNNING", "RUNNING", "PENDING", "PENDING")

	got, err := m.ModifyCluster(c.ID, driver.ModifyClusterInput{StepConcurrencyLevel: ptr(int32(2))})
	if err != nil || got.StepConcurrency != 2 {
		t.Fatalf("ModifyCluster: %+v, %v", got, err)
	}

	wantStates(t, m, c.ID, "RUNNING", "RUNNING", "RUNNING", "PENDING")

	clock.Advance(10 * time.Second)
	wantStates(t, m, c.ID, "WAITING", "COMPLETED", "COMPLETED", "COMPLETED")

	bad := steps("x")
	bad[0].ActionOnFailure = "CANCEL_AND_WAIT"

	if _, err := m.AddJobFlowSteps(c.ID, bad); err == nil {
		t.Error("CANCEL_AND_WAIT accepted with step concurrency 2")
	}

	for _, n := range []int32{0, 257} {
		if _, err := m.ModifyCluster(c.ID, driver.ModifyClusterInput{StepConcurrencyLevel: ptr(n)}); err == nil {
			t.Errorf("StepConcurrencyLevel %d accepted", n)
		}
	}

	if _, err := m.ModifyCluster("j-NOPE", driver.ModifyClusterInput{}); err == nil {
		t.Error("unknown cluster accepted")
	}
}

func TestAddJobFlowStepsLimit(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, true)

	many := make([]string, 257)
	if _, err := m.AddJobFlowSteps(c.ID, steps(many...)); err == nil {
		t.Error("257 active steps accepted")
	}

	if _, err := m.AddJobFlowSteps(c.ID, steps(many[:256]...)); err != nil {
		t.Errorf("256 steps: %v", err)
	}
}

func TestCancelSteps(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true)
	clock.Advance(2 * time.Second)

	ids, err := m.AddJobFlowSteps(c.ID, steps("run", "wait", "next"))
	if err != nil {
		t.Fatal(err)
	}

	info, err := m.CancelSteps(c.ID, []string{ids[0], ids[1], "s-NOPE"})
	if err != nil {
		t.Fatal(err)
	}

	if info[0].Status != "SUBMITTED" || info[1].Status != "SUBMITTED" || info[2].Status != "FAILED" {
		t.Errorf("info = %+v", info)
	}

	// The canceling step keeps its slot until it is gone.
	wantStates(t, m, c.ID, "RUNNING", "CANCEL_PENDING", "CANCELLED", "PENDING")

	clock.Advance(time.Second)
	wantStates(t, m, c.ID, "RUNNING", "CANCELLED", "CANCELLED", "RUNNING")

	again, err := m.CancelSteps(c.ID, ids[:1])
	if err != nil || again[0].Status != "FAILED" || again[0].Reason == "" {
		t.Errorf("second cancel: %+v, %v", again, err)
	}

	clock.Advance(5 * time.Second)
	wantStates(t, m, c.ID, "WAITING", "CANCELLED", "CANCELLED", "COMPLETED")

	if _, err := m.CancelSteps(c.ID, nil); err == nil {
		t.Error("empty step list accepted")
	}

	if _, err := m.CancelSteps(c.ID, make([]string, 257)); err == nil {
		t.Error("257 step ids accepted")
	}
}

func TestCancelStepsReleaseRules(t *testing.T) {
	for _, tc := range []struct {
		release string
		callOK  bool
		running string
	}{
		{"emr-4.7.2", false, ""},
		{"emr-5.0.0", false, ""},
		{"emr-5.27.1", true, "FAILED"},
		{"emr-5.28.0", true, "SUBMITTED"},
	} {
		m, clock := newMock(t, true)

		c, err := m.RunJobFlow(&driver.RunJobFlowInput{
			Name: ptr("c"), ReleaseLabel: ptr(tc.release), Steps: steps("a"), Instances: &driver.JobFlowInstancesConfig{},
		})
		if err != nil {
			t.Fatal(err)
		}

		clock.Advance(2 * time.Second)

		list, _ := m.ListSteps(c.ID, driver.StepFilter{})

		info, err := m.CancelSteps(c.ID, []string{list[0].ID})
		if (err == nil) != tc.callOK || (err == nil && info[0].Status != tc.running) {
			t.Errorf("%s: %+v, %v", tc.release, info, err)
		}
	}
}

func TestTerminateCancelsUnfinishedSteps(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true, steps("a", "b")...)
	clock.Advance(2 * time.Second)

	if err := m.TerminateJobFlows([]string{c.ID}); err != nil {
		t.Fatal(err)
	}

	wantStates(t, m, c.ID, "TERMINATING", "CANCELLED", "CANCELLED")

	clock.Advance(time.Second)

	got := describe(t, m, c.ID)
	if got.State != "TERMINATED" || got.StateChangeCode != "USER_REQUEST" {
		t.Errorf("%s %s", got.State, got.StateChangeCode)
	}
}

func TestTerminateWhileStarting(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true)

	if err := m.TerminateJobFlows([]string{c.ID}); err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Hour)

	got := describe(t, m, c.ID)
	if got.State != "TERMINATED" || !got.Ready.IsZero() || got.NormalizedInstanceHours != 0 {
		t.Errorf("%s ready=%v hours=%d", got.State, got.Ready, got.NormalizedInstanceHours)
	}
}

func TestNormalizedInstanceHours(t *testing.T) {
	m, clock := newMock(t, false)
	c := launch(t, m, true) // 3 x m5.xlarge, factor 8

	check := func(when string, want int32) {
		t.Helper()

		if got := describe(t, m, c.ID).NormalizedInstanceHours; got != want {
			t.Errorf("%s: hours = %d, want %d", when, got, want)
		}
	}

	check("at launch", 0)
	clock.Advance(time.Minute)
	check("first hour", 24)
	clock.Advance(time.Hour)
	check("second hour", 48)

	groups, _ := m.ListInstanceGroups(c.ID)
	if err := m.ModifyInstanceGroups([]driver.InstanceGroupModifyInput{
		{InstanceGroupID: &groups[1].ID, InstanceCount: ptr(int32(1))},
	}); err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Hour)
	check("after shrinking", 16+24*2)

	if err := m.TerminateJobFlows([]string{c.ID}); err != nil {
		t.Fatal(err)
	}

	clock.Advance(100 * time.Hour)
	check("after termination", 16+24*2)

	if got := m.ListClusters(driver.ClusterFilter{})[0].NormalizedInstanceHours; got != 64 {
		t.Errorf("ListClusters hours = %d", got)
	}
}

// The documented example: 10 r3.8xlarge nodes for one hour are 640 hours.
func TestNormalizedInstanceHoursLargeSizes(t *testing.T) {
	for typ, want := range map[string]int32{
		"r3.8xlarge": 640, "m5.large": 40, "t3.nano": 3, "m7i.metal-24xl": 1920, "m5.metal": 0,
	} {
		m, clock := newMock(t, false)

		c, err := m.RunJobFlow(&driver.RunJobFlowInput{Name: ptr("c"), Instances: &driver.JobFlowInstancesConfig{
			MasterInstanceType: ptr(typ), InstanceCount: ptr(int32(10)),
		}})
		if err != nil {
			t.Fatal(err)
		}

		clock.Advance(time.Hour)

		if got := describe(t, m, c.ID).NormalizedInstanceHours; got != want {
			t.Errorf("%s: %d, want %d", typ, got, want)
		}
	}
}

func TestSnapshotResumesLifecycle(t *testing.T) {
	src, clock := newMock(t, true)
	c := launch(t, src, false, steps("a")...)
	clock.Advance(2 * time.Second)
	wantStates(t, src, c.ID, "RUNNING", "RUNNING")

	raw, err := src.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	// The target has settling off: the restored work still runs its course.
	dst := emr.New(&config.Options{Clock: clock})
	if err := dst.Restore(context.Background(), raw); err != nil {
		t.Fatal(err)
	}

	wantStates(t, dst, c.ID, "RUNNING", "RUNNING")
	clock.Advance(11 * time.Second)

	if !dst.Tick(clock.Now()) {
		t.Error("Tick reported no change")
	}

	wantStates(t, dst, c.ID, "TERMINATED", "COMPLETED")
}

// A snapshot from before the lifecycle was modeled has no timestamps on steps
// and nodes, and its terminated clusters still list running nodes.
func TestRestoreOlderSnapshot(t *testing.T) {
	src, clock := newMock(t, false)
	live := launch(t, src, true, steps("a")...)
	dead := launch(t, src, true, steps("a")...)

	if err := src.TerminateJobFlows([]string{dead.ID}); err != nil {
		t.Fatal(err)
	}

	raw, err := src.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}

	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}

	raw, _ = json.Marshal(stripNew(doc))
	if strings.Contains(string(raw), "InstanceCollectionType") {
		t.Fatal("test did not produce an older snapshot")
	}

	dst := emr.New(&config.Options{Clock: clock})
	if err := dst.Restore(context.Background(), raw); err != nil {
		t.Fatal(err)
	}

	clock.Advance(time.Minute)

	got := describe(t, dst, live.ID)
	if got.State != "WAITING" || got.InstanceCollectionType != "INSTANCE_GROUP" || got.NormalizedInstanceHours != 24 {
		t.Errorf("live: %s %q %d", got.State, got.InstanceCollectionType, got.NormalizedInstanceHours)
	}

	list, _ := dst.ListSteps(live.ID, driver.StepFilter{})
	if list[0].Started == nil || list[0].Ended == nil {
		t.Errorf("step timeline: %+v", list[0])
	}

	insts, _ := dst.ListInstances(dead.ID, driver.InstanceFilter{})
	if len(insts) != 3 || insts[0].State != "TERMINATED" {
		t.Errorf("dead cluster nodes: %+v", insts)
	}

	if b := dst.GetBlockPublicAccessConfiguration(); b == nil || !*b.Configuration.BlockPublicSecurityGroupRules {
		t.Errorf("block public access: %+v", b)
	}

	if _, err := dst.AddJobFlowSteps(live.ID, steps("b")); err != nil {
		t.Errorf("AddJobFlowSteps: %v", err)
	}
}

// stripNew removes every member older snapshots do not have.
func stripNew(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{
			"InstanceCollectionType", "Started", "Ended", "Ready", "DueAt", "PhaseDuration", "StepDuration",
			"InstanceFleets", "ManagedScaling", "RetiredInstanceHours", "NormalizedInstanceHours", "blockPublicAccess",
		} {
			if _, isCluster := x["ReleaseLabel"]; k == "Ready" && isCluster {
				continue
			}

			delete(x, k)
		}

		// Nodes of a terminated cluster were left RUNNING.
		if _, isNode := x["Ec2InstanceID"]; isNode {
			x["State"] = "RUNNING"
			delete(x, "End")
		}

		for k := range x {
			x[k] = stripNew(x[k])
		}
	case []any:
		for i := range x {
			x[i] = stripNew(x[i])
		}
	}

	return v
}

func TestConcurrentUse(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true)
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 50 {
			clock.Advance(time.Second)
			m.Tick(clock.Now())
		}
	}()

	for range 50 {
		ids, err := m.AddJobFlowSteps(c.ID, steps("a"))
		if err != nil {
			t.Error(err)

			break
		}

		_, _ = m.CancelSteps(c.ID, ids)
		m.ListClusters(driver.ClusterFilter{})
		_, _ = m.ListInstances(c.ID, driver.InstanceFilter{})
	}

	<-done
}
