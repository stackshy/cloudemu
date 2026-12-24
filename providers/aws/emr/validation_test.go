package emr_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func withAction(action string) []driver.StepConfig {
	st := steps("a")
	st[0].ActionOnFailure = action

	return st
}

// RunJobFlow and AddJobFlowSteps check their steps the same way.
func TestStepValidation(t *testing.T) {
	const (
		enumError        = "at 'steps.actionOnFailure' failed to satisfy constraint"
		concurrencyError = "is not valid when StepConcurrencyLevel is greater than 1"
	)

	for name, tc := range map[string]struct {
		concurrency int32
		steps       []driver.StepConfig
		want        string // part of the error, empty when the steps are valid
	}{
		"none":                           {1, withAction(""), ""},
		"CONTINUE":                       {1, withAction("CONTINUE"), ""},
		"CANCEL_AND_WAIT":                {1, withAction("CANCEL_AND_WAIT"), ""},
		"TERMINATE_CLUSTER":              {1, withAction("TERMINATE_CLUSTER"), ""},
		"TERMINATE_JOB_FLOW":             {1, withAction("TERMINATE_JOB_FLOW"), ""},
		"unknown action":                 {1, withAction("BOGUS"), enumError},
		"unknown action, concurrent":     {5, withAction("BOGUS"), enumError},
		"CONTINUE, concurrent":           {5, withAction("CONTINUE"), ""},
		"TERMINATE_CLUSTER, concurrent":  {5, withAction("TERMINATE_CLUSTER"), concurrencyError},
		"TERMINATE_JOB_FLOW, concurrent": {5, withAction("TERMINATE_JOB_FLOW"), concurrencyError},
		"256 steps":                      {1, steps(make([]string, 256)...), ""},
		"257 steps":                      {1, steps(make([]string, 257)...), "256"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := newMock(t, false)
			run := func(st []driver.StepConfig) (*driver.Cluster, error) {
				return m.RunJobFlow(&driver.RunJobFlowInput{
					Name: ptr("c"), StepConcurrencyLevel: &tc.concurrency, Steps: st,
					Instances: &driver.JobFlowInstancesConfig{KeepJobFlowAliveWhenNoSteps: ptr(true)},
				})
			}

			_, err := run(tc.steps)
			wantValidation(t, "RunJobFlow", err, tc.want)

			if n := len(m.ListClusters(driver.ClusterFilter{})); tc.want != "" && n != 0 {
				t.Errorf("rejected RunJobFlow left %d clusters", n)
			}

			c, err := run(nil)
			if err != nil {
				t.Fatal(err)
			}

			_, err = m.AddJobFlowSteps(c.ID, tc.steps)
			wantValidation(t, "AddJobFlowSteps", err, tc.want)
		})
	}
}

func wantValidation(t *testing.T, what string, err error, want string) {
	t.Helper()

	if want == "" {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}

		return
	}

	var invalid *driver.ValidationError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: err = %v, want a ValidationError with %q", what, err, want)
	}
}

// Fleet clusters are measured in fleet units, group clusters in instances or vCPU.
func TestManagedScalingUnitMatchesCollection(t *testing.T) {
	groups := &driver.JobFlowInstancesConfig{MasterInstanceType: ptr("m5.xlarge")}
	fleets := &driver.JobFlowInstancesConfig{InstanceFleets: []driver.InstanceFleetConfig{{
		InstanceFleetType: "MASTER", TargetOnDemandCapacity: ptr(int32(1)),
		InstanceTypeConfigs: []driver.InstanceTypeConfig{{InstanceType: ptr("m5.xlarge")}},
	}}}

	for _, tc := range []struct {
		name  string
		nodes *driver.JobFlowInstancesConfig
		unit  string
		want  string
	}{
		{"groups", groups, "Instances", ""},
		{"groups", groups, "VCPU", ""},
		{"groups", groups, "InstanceFleetUnits", "instance groups"},
		{"fleets", fleets, "InstanceFleetUnits", ""},
		{"fleets", fleets, "Instances", "instance fleets"},
		{"fleets", fleets, "VCPU", "instance fleets"},
	} {
		t.Run(tc.name+" "+tc.unit, func(t *testing.T) {
			m, _ := newMock(t, false)
			policy := &driver.ManagedScalingPolicy{ComputeLimits: &driver.ComputeLimits{
				UnitType: tc.unit, MinimumCapacityUnits: ptr(int32(1)), MaximumCapacityUnits: ptr(int32(2)),
			}}

			_, err := runWithPolicy(m, tc.nodes, policy)
			wantValidation(t, "RunJobFlow", err, tc.want)

			c, err := runWithPolicy(m, tc.nodes, nil)
			if err != nil {
				t.Fatal(err)
			}

			wantValidation(t, "PutManagedScalingPolicy", m.PutManagedScalingPolicy(c.ID, policy), tc.want)

			if got, _ := m.GetManagedScalingPolicy(c.ID); (got != nil) != (tc.want == "") {
				t.Errorf("stored policy = %+v", got)
			}
		})
	}
}

func runWithPolicy(
	m *emr.Mock, nodes *driver.JobFlowInstancesConfig, p *driver.ManagedScalingPolicy,
) (*driver.Cluster, error) {
	return m.RunJobFlow(&driver.RunJobFlowInput{
		Name: ptr("c"), ReleaseLabel: ptr("emr-7.1.0"), Instances: nodes, ManagedScalingPolicy: p,
	})
}
