package emr_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func ptr[T any](v T) *T { return &v }

func TestClusterAndStepsLifecycle(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := config.NewFakeClock(now)
	m := emr.New(&config.Options{AccountID: "123456789012", Region: "us-east-1", Clock: clock})
	input := &driver.RunJobFlowInput{Name: ptr("test"), Instances: &driver.JobFlowInstancesConfig{KeepJobFlowAliveWhenNoSteps: ptr(true), InstanceCount: ptr(int32(1)), MasterInstanceType: ptr("m5.xlarge")}, Applications: []driver.ApplicationInput{{Name: ptr("Spark"), Args: []string{"original"}}}}
	c, err := m.RunJobFlow(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != "WAITING" || !c.Creation.Equal(now) {
		t.Fatalf("cluster: %+v", c)
	}
	input.Applications[0].Args[0] = "caller mutation"
	c.Applications[0].Args[0] = "result mutation"
	got, err := m.DescribeCluster(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Applications[0].Args[0] != "original" {
		t.Fatal("cluster aliases caller data")
	}
	args := []string{"original"}
	ids, err := m.AddJobFlowSteps(t.Context(), c.ID, []driver.StepConfig{{Name: ptr("job"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: ptr("command-runner.jar"), Args: args}}})
	if err != nil {
		t.Fatal(err)
	}
	args[0] = "mutated"
	steps, err := m.ListSteps(t.Context(), c.ID, driver.StepFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].ID != ids[0] || steps[0].State != "COMPLETED" || steps[0].Args[0] != "original" {
		t.Fatalf("steps: %+v", steps)
	}
	steps[0].Args[0] = "result mutation"
	step, err := m.DescribeStep(t.Context(), c.ID, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if step.Args[0] != "original" {
		t.Fatal("step aliases stored data")
	}
	clock.Advance(time.Minute)
	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatal(err)
	}
	got, err = m.DescribeCluster(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "TERMINATED" || got.End == nil || !got.End.Equal(clock.Now()) {
		t.Fatalf("terminated: %+v", got)
	}
	if _, err := m.AddJobFlowSteps(t.Context(), c.ID, nil); err == nil {
		t.Fatal("terminated cluster accepted steps")
	}
}

func TestProtectionAndSecurityConfiguration(t *testing.T) {
	m := emr.New(config.NewOptions())
	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{Name: ptr("protected"), Instances: &driver.JobFlowInstancesConfig{TerminationProtected: ptr(true)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err == nil {
		t.Fatal("protected cluster terminated")
	}
	if err := m.SetTerminationProtection(t.Context(), []string{c.ID}, false); err != nil {
		t.Fatal(err)
	}
	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSecurityConfiguration(t.Context(), "config", "{}"); err != nil {
		t.Fatal(err)
	}
	sc, err := m.DescribeSecurityConfiguration(t.Context(), "config")
	if err != nil {
		t.Fatal(err)
	}
	sc.Config = "mutated"
	sc, err = m.DescribeSecurityConfiguration(t.Context(), "config")
	if err != nil || sc.Config != "{}" {
		t.Fatalf("security config: %+v, %v", sc, err)
	}
}
