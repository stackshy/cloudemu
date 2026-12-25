package emr

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestProviderCRUDFiltersTagsAndValidation(t *testing.T) {
	now := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(now)
	m := New(&config.Options{AccountID: "123456789012", Region: "us-east-1", Clock: fc})

	// Validation negative cases.
	badInputs := []*driver.RunJobFlowInput{
		nil,
		{Instances: &driver.JobFlowInstancesConfig{}},
		{Name: strp("n")},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{InstanceCount: i32p(0)}},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{}, StepConcurrencyLevel: i32p(0)},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{}, StepConcurrencyLevel: i32p(257)},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{}, ReleaseLabel: strp("bad-label")},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{
			InstanceGroups: []driver.InstanceGroupConfigInput{{Name: strp("g"), InstanceCount: i32p(0)}},
		}},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{}, AutoTerminationPolicy: &driver.AutoTerminationPolicy{IdleTimeout: ptrInt64(59)}},
		{Name: strp("n"), Instances: &driver.JobFlowInstancesConfig{}, AutoTerminationPolicy: &driver.AutoTerminationPolicy{IdleTimeout: ptrInt64(604801)}},
	}
	for i, in := range badInputs {
		if _, err := m.RunJobFlow(in); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}

	c, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name:         strp("full"),
		ReleaseLabel: strp("emr-7.0.0"),
		Instances: &driver.JobFlowInstancesConfig{
			InstanceCount:               i32p(2),
			MasterInstanceType:          strp("m5.xlarge"),
			KeepJobFlowAliveWhenNoSteps: ptrBool(true),
		},
		BootstrapActions: []driver.BootstrapActionConfigInput{{
			Name:                  strp("init"),
			ScriptBootstrapAction: &driver.ScriptBootstrapActionConfigInput{Path: strp("s3://b/s.sh"), Args: []string{"--x"}},
		}},
		Tags:  []driver.TagInput{{Key: strp("k1"), Value: strp("v1")}},
		Steps: []driver.StepConfig{{Name: strp("s1"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("j.jar"), Properties: []driver.KeyValueWire{{Key: strp("p"), Value: strp("1")}}}}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	// Filters on ListClusters.
	after := now.Add(time.Second)
	before := now.Add(-time.Second)
	if got := m.ListClusters(driver.ClusterFilter{CreatedAfter: &after}); len(got) != 0 {
		t.Fatalf("CreatedAfter filter = %d, want 0", len(got))
	}
	if got := m.ListClusters(driver.ClusterFilter{CreatedBefore: &before}); len(got) != 0 {
		t.Fatalf("CreatedBefore filter = %d, want 0", len(got))
	}
	if got := m.ListClusters(driver.ClusterFilter{States: map[string]bool{stateTerminated: true}}); len(got) != 0 {
		t.Fatalf("States filter = %d, want 0", len(got))
	}

	// Tags upsert + remove.
	if err := m.AddTags(c.ID, []driver.TagInput{{Key: strp("k1"), Value: strp("v2")}, {Key: strp("k2"), Value: strp("v3")}}); err != nil {
		t.Fatalf("AddTags: %v", err)
	}
	if err := m.RemoveTags(c.ID, []string{"k1", "missing"}); err != nil {
		t.Fatalf("RemoveTags: %v", err)
	}
	gotC, _ := m.DescribeCluster(c.ID)
	if len(gotC.Tags) != 1 || gotC.Tags[0].Key != "k2" {
		t.Fatalf("tags after remove = %+v", gotC.Tags)
	}
	if err := m.AddTags("j-missing", nil); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("AddTags missing = %v", err)
	}
	if err := m.RemoveTags("j-missing", nil); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("RemoveTags missing = %v", err)
	}

	// Bootstrap actions & instance filters.
	bas, err := m.ListBootstrapActions(c.ID)
	if err != nil || len(bas) != 1 || bas[0].ScriptPath != "s3://b/s.sh" {
		t.Fatalf("ListBootstrapActions = %+v, %v", bas, err)
	}
	groups, err := m.ListInstanceGroups(c.ID)
	if err != nil || len(groups) != 2 {
		t.Fatalf("ListInstanceGroups = %+v, %v", groups, err)
	}
	insts, err := m.ListInstances(c.ID, driver.InstanceFilter{GroupID: groups[0].ID, GroupTypes: map[string]bool{"MASTER": true}, States: map[string]bool{instanceStateRunning: true}})
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstances = %+v, %v", insts, err)
	}

	// AddInstanceGroups + ModifyInstanceGroups (shrink + nil + errors).
	_, addedIDs, err := m.AddInstanceGroups(c.ID, []driver.InstanceGroupConfigInput{{Name: strp("Task"), InstanceType: strp("m5.large"), InstanceCount: i32p(2)}})
	if err != nil || len(addedIDs) != 1 {
		t.Fatalf("AddInstanceGroups: %v", err)
	}
	if err := m.ModifyInstanceGroups([]driver.InstanceGroupModifyInput{
		{InstanceGroupID: &addedIDs[0]},
		{InstanceGroupID: &addedIDs[0], InstanceCount: i32p(1)},
	}); err != nil {
		t.Fatalf("ModifyInstanceGroups shrink: %v", err)
	}
	if err := m.ModifyInstanceGroups([]driver.InstanceGroupModifyInput{{InstanceGroupID: &addedIDs[0], InstanceCount: i32p(-1)}}); err == nil {
		t.Fatal("expected negative InstanceCount error")
	}
	if err := m.ModifyInstanceGroups([]driver.InstanceGroupModifyInput{{InstanceGroupID: strp("ig-missing"), InstanceCount: i32p(1)}}); err == nil {
		t.Fatal("expected unknown group error")
	}

	// CancelSteps on PENDING, COMPLETED, and missing step IDs.
	m.mu.Lock()
	stored, _ := m.clusters.Get(c.ID)
	stored.Steps = append(stored.Steps, &driver.Step{ID: "s-pend", State: stepPending})
	m.mu.Unlock()

	cancelRes, err := m.CancelSteps(c.ID, []string{"s-pend", c.Steps[0].ID, "s-missing"})
	if err != nil || len(cancelRes) != 3 {
		t.Fatalf("CancelSteps: %+v, %v", cancelRes, err)
	}
	if cancelRes[0].Status != cancelSubmitted || cancelRes[1].Status != cancelFailed || cancelRes[2].Status != cancelFailed {
		t.Fatalf("cancel results = %+v", cancelRes)
	}

	// ListSteps with filter and DescribeStep missing.
	if gotSteps, err := m.ListSteps(c.ID, driver.StepFilter{States: map[string]bool{stepCancelled: true}, IDs: map[string]bool{"s-pend": true}}); err != nil || len(gotSteps) != 1 {
		t.Fatalf("ListSteps filtered = %+v, %v", gotSteps, err)
	}
	if _, err := m.DescribeStep(c.ID, "s-missing"); err == nil {
		t.Fatal("expected missing step error")
	}

	// Auto-termination set/get/remove.
	if err := m.PutAutoTerminationPolicy(c.ID, &driver.AutoTerminationPolicy{IdleTimeout: ptrInt64(120)}); err != nil {
		t.Fatalf("PutAutoTerminationPolicy: %v", err)
	}
	if p, err := m.GetAutoTerminationPolicy(c.ID); err != nil || p.IdleTimeout == nil || *p.IdleTimeout != 120 {
		t.Fatalf("GetAutoTerminationPolicy = %+v, %v", p, err)
	}
	if err := m.PutAutoTerminationPolicy(c.ID, nil); err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PutAutoTerminationPolicy(nil) = %v, want InvalidArgument", err)
	}
	if err := m.RemoveAutoTerminationPolicy(c.ID); err != nil {
		t.Fatalf("RemoveAutoTerminationPolicy: %v", err)
	}
	if p, err := m.GetAutoTerminationPolicy(c.ID); err != nil || p.IdleTimeout != nil {
		t.Fatalf("GetAutoTerminationPolicy after remove = %+v, %v", p, err)
	}

	// Security configuration validation/delete/list.
	if _, err := m.CreateSecurityConfiguration("", "{}"); err == nil {
		t.Fatal("expected empty name error")
	}
	if _, err := m.CreateSecurityConfiguration("sc1", ""); err == nil {
		t.Fatal("expected empty body error")
	}
	if _, err := m.CreateSecurityConfiguration("sc1", "{}"); err != nil {
		t.Fatalf("CreateSecurityConfiguration: %v", err)
	}
	if _, err := m.CreateSecurityConfiguration("sc1", "{}"); err == nil {
		t.Fatal("expected duplicate error")
	}
	if list := m.ListSecurityConfigurations(); len(list) != 1 || list[0].Name != "sc1" {
		t.Fatalf("ListSecurityConfigurations = %+v", list)
	}
	if err := m.DeleteSecurityConfiguration("sc1"); err != nil {
		t.Fatalf("DeleteSecurityConfiguration: %v", err)
	}
	if err := m.DeleteSecurityConfiguration("sc1"); err == nil {
		t.Fatal("expected missing delete error")
	}
}

func TestConcurrentLifecycleAndTick(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))
	cw := cloudwatch.New(opts)
	m := New(opts)
	m.SetMonitoring(cw)

	c, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name:      strp("concurrent"),
		Instances: &driver.JobFlowInstancesConfig{InstanceCount: i32p(2), MasterInstanceType: strp("m5.xlarge")},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	var wg sync.WaitGroup

	for i := range 20 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			_, _ = m.AddJobFlowSteps(c.ID, []driver.StepConfig{{Name: strp("step"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: strp("j.jar")}}})
			_, _ = m.DescribeCluster(c.ID)
			_ = m.Tick(context.Background(), fc.Now().Add(time.Duration(idx)*5*time.Minute))
			_, _ = snapshottest.Take(context.Background(), m, snapshot.Options{})
		}(i)
	}

	wg.Wait()
}

func ptrBool(v bool) *bool { return &v }

func ptrInt64(v int64) *int64 { return &v }

func TestInstanceCountUpperBound(t *testing.T) {
	m := New(&config.Options{AccountID: "123456789012", Region: "us-east-1"})

	// RunJobFlow: uniform InstanceCount above 2001 (1 master + 2000 core) must fail before allocation.
	if _, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name:      strp("too-big-uniform"),
		Instances: &driver.JobFlowInstancesConfig{InstanceCount: i32p(2002), MasterInstanceType: strp("m5.xlarge")},
	}); err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("uniform InstanceCount=2002 err = %v, want InvalidArgument/ValidationError", err)
	}

	// RunJobFlow: explicit InstanceGroup above 2000 must fail before allocation.
	if _, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name: strp("too-big-group"),
		Instances: &driver.JobFlowInstancesConfig{
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: strp("Core"), InstanceRole: "CORE", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(2001)},
			},
		},
	}); err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("group InstanceCount=2001 err = %v, want InvalidArgument/ValidationError", err)
	}

	// At boundary 2000 must succeed.
	c, err := m.RunJobFlow(&driver.RunJobFlowInput{
		Name: strp("max-group"),
		Instances: &driver.JobFlowInstancesConfig{
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: strp("Master"), InstanceRole: "MASTER", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(1)},
				{Name: strp("Core"), InstanceRole: "CORE", InstanceType: strp("m5.xlarge"), InstanceCount: i32p(2000)},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow at 2000: %v", err)
	}

	// AddInstanceGroups above 2000 must fail before allocation.
	if _, _, err := m.AddInstanceGroups(c.ID, []driver.InstanceGroupConfigInput{
		{Name: strp("Task"), InstanceRole: "TASK", InstanceType: strp("m5.large"), InstanceCount: i32p(2001)},
	}); err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("AddInstanceGroups 2001 err = %v, want InvalidArgument/ValidationError", err)
	}

	groups, err := m.ListInstanceGroups(c.ID)
	if err != nil || len(groups) != 2 {
		t.Fatalf("ListInstanceGroups = %+v, %v", groups, err)
	}

	// ModifyInstanceGroups: 2nd config invalid must fail atomically without modifying 1st group.
	if err := m.ModifyInstanceGroups([]driver.InstanceGroupModifyInput{
		{InstanceGroupID: &groups[0].ID, InstanceCount: i32p(2)},
		{InstanceGroupID: &groups[1].ID, InstanceCount: i32p(2001)},
	}); err == nil || !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ModifyInstanceGroups 2001 err = %v, want InvalidArgument/ValidationError", err)
	}

	afterGroups, err := m.ListInstanceGroups(c.ID)
	if err != nil || afterGroups[0].Requested != 1 {
		t.Fatalf("ModifyInstanceGroups mutated first group on failed batch: %+v, %v", afterGroups, err)
	}
}
