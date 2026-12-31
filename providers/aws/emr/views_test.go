package emr_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func ebs() *driver.EbsConfiguration {
	return &driver.EbsConfiguration{EbsBlockDeviceConfigs: []driver.EbsBlockDeviceConfig{
		{VolumeSpecification: &driver.VolumeSpecification{VolumeType: ptr("gp3"), SizeInGB: ptr(int32(32))}}, // one volume
		{VolumeSpecification: &driver.VolumeSpecification{VolumeType: ptr("gp2")}, VolumesPerInstance: ptr(int32(2))},
	}}
}

func wantDevices(t *testing.T, got []driver.EbsBlockDevice) {
	t.Helper()

	var names, types []string
	for _, d := range got {
		names = append(names, d.Device)
		types = append(types, *d.VolumeSpecification.VolumeType)
	}

	if !slices.Equal(names, []string{"/dev/sdb", "/dev/sdc", "/dev/sdd"}) || !slices.Equal(types, []string{"gp3", "gp2", "gp2"}) {
		t.Errorf("devices %v of types %v", names, types)
	}
}

func wantClusterTerminated(t *testing.T, what, code, message string) {
	t.Helper()

	if code != "CLUSTER_TERMINATED" || message != "Job flow terminated" {
		t.Errorf("%s: reason %q %q", what, code, message)
	}
}

// TestGroupReadValues: Go code sees the disks, the policy state, the last applied
// configurations and the reason of a terminated group that the server returns.
func TestGroupReadValues(t *testing.T) {
	m, _ := newMock(t, false)
	policy := &driver.AutoScalingPolicy{
		Constraints: &driver.ScalingConstraints{MinCapacity: ptr(int32(1)), MaxCapacity: ptr(int32(2))},
		Rules: []driver.ScalingRule{{
			Name:   ptr("r"),
			Action: &driver.ScalingAction{SimpleScalingPolicyConfiguration: &driver.SimpleScalingPolicyConfiguration{ScalingAdjustment: ptr(int32(1))}},
			Trigger: &driver.ScalingTrigger{CloudWatchAlarmDefinition: &driver.CloudWatchAlarmDefinition{
				ComparisonOperator: "GREATER_THAN", MetricName: ptr("m"), Period: ptr(int32(300)), Threshold: ptr(1.0),
			}},
		}},
	}
	conf := []driver.Configuration{{Classification: "yarn-site", Properties: map[string]string{"a": "1"}}}

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: ptr("c"), ReleaseLabel: ptr("emr-7.1.0"),
		Instances: &driver.JobFlowInstancesConfig{KeepJobFlowAliveWhenNoSteps: ptr(true), InstanceGroups: []driver.InstanceGroupConfigInput{
			{InstanceRole: "MASTER", InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(1))},
			{InstanceRole: "CORE", InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(1)), EbsConfiguration: ebs()},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	core := c.InstanceGroups[1]
	wantDevices(t, core.EbsBlockDevices)

	if core.AutoScalingState != "" || core.StateChangeCode != "" {
		t.Errorf("new group: policy state %q, reason %q", core.AutoScalingState, core.StateChangeCode)
	}

	_, scaled, err := m.PutAutoScalingPolicy(t.Context(), c.ID, core.ID, policy)
	if err != nil || scaled.AutoScalingState != "ATTACHED" {
		t.Fatalf("PutAutoScalingPolicy: %+v, %v", scaled, err)
	}

	if err := m.ModifyInstanceGroups(t.Context(),
		[]driver.InstanceGroupModifyInput{{InstanceGroupID: &core.ID, Configurations: conf}}); err != nil {
		t.Fatal(err)
	}

	core = must(m.ListInstanceGroups(t.Context(), c.ID))[1]
	wantDevices(t, core.EbsBlockDevices)

	if core.AutoScalingState != "ATTACHED" || core.LastAppliedConfigurationsVersion != 1 ||
		len(core.LastAppliedConfigurations) != 1 || core.LastAppliedConfigurations[0].Properties["a"] != "1" {
		t.Errorf("group: %+v", core)
	}

	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatal(err)
	}

	for _, g := range must(m.ListInstanceGroups(t.Context(), c.ID)) {
		wantClusterTerminated(t, g.GroupType, g.StateChangeCode, g.StateChangeMessage)
	}

	for _, i := range must(m.ListInstances(t.Context(), c.ID, driver.InstanceFilter{})) {
		wantClusterTerminated(t, i.ID, i.StateChangeCode, i.StateChangeMessage)
	}
}

func TestFleetReadValues(t *testing.T) {
	m, _ := newMock(t, false)

	c, err := launchFleets(t, m, "emr-6.15.0", fleet("MASTER", 1, 0),
		fleet("CORE", 1, 0, driver.InstanceTypeConfig{InstanceType: ptr("m5.xlarge"), EbsConfiguration: ebs()}))
	if err != nil {
		t.Fatal(err)
	}

	wantDevices(t, c.InstanceFleets[1].InstanceTypeConfigs[0].EbsBlockDevices)

	if err := m.TerminateJobFlows(t.Context(), []string{c.ID}); err != nil {
		t.Fatal(err)
	}

	fleets := firstPage(m.ListInstanceFleets(t.Context(), c.ID, ""))
	wantDevices(t, fleets[1].InstanceTypeConfigs[0].EbsBlockDevices)
	wantClusterTerminated(t, "fleet", fleets[1].StateChangeCode, fleets[1].StateChangeMessage)
}

// TestRunJobFlowStepRole: a step keeps its own runtime role, and the request's
// role is for the steps without one.
func TestRunJobFlowStepRole(t *testing.T) {
	m, _ := newMock(t, false)

	own := steps("a", "b")
	own[0].ExecutionRoleArn = "arn:own"

	for request, want := range map[string][]string{"": {"arn:own", ""}, "arn:all": {"arn:own", "arn:all"}} {
		in := &driver.RunJobFlowInput{
			Name: ptr("c"), ReleaseLabel: ptr("emr-7.1.0"), Steps: own,
			Instances: &driver.JobFlowInstancesConfig{KeepJobFlowAliveWhenNoSteps: ptr(true)},
		}
		if request != "" {
			in.StepExecutionRoleArn = &request
		}

		c := must(m.RunJobFlow(t.Context(), in))
		if got := []string{c.Steps[0].ExecutionRoleArn, c.Steps[1].ExecutionRoleArn}; !slices.Equal(got, want) {
			t.Errorf("request role %q: steps have %v, want %v", request, got, want)
		}
	}
}

// TestNilInputs: a Go caller that passes nil gets an error, not a panic.
func TestNilInputs(t *testing.T) {
	m, _ := newMock(t, false)
	ctx := t.Context()

	for name, call := range map[string]func(*emr.Mock) error{
		"RunJobFlow":                 func(m *emr.Mock) error { _, err := m.RunJobFlow(ctx, nil); return err },
		"CreateStudio":               func(m *emr.Mock) error { _, err := m.CreateStudio(ctx, nil); return err },
		"UpdateStudio":               func(m *emr.Mock) error { return m.UpdateStudio(ctx, nil) },
		"CreateStudioSessionMapping": func(m *emr.Mock) error { return m.CreateStudioSessionMapping(ctx, nil) },
		"GetStudioSessionMapping":    func(m *emr.Mock) error { _, err := m.GetStudioSessionMapping(ctx, nil); return err },
		"UpdateStudioSessionMapping": func(m *emr.Mock) error { return m.UpdateStudioSessionMapping(ctx, nil) },
		"DeleteStudioSessionMapping": func(m *emr.Mock) error { return m.DeleteStudioSessionMapping(ctx, nil) },
		"StartNotebookExecution":     func(m *emr.Mock) error { _, err := m.StartNotebookExecution(ctx, nil); return err },
		"PutManagedScalingPolicy":    func(m *emr.Mock) error { return m.PutManagedScalingPolicy(ctx, "j", nil) },
		"PutBlockPublicAccess":       func(m *emr.Mock) error { return m.PutBlockPublicAccessConfiguration(ctx, nil) },
		"AddInstanceFleet":           func(m *emr.Mock) error { _, _, err := m.AddInstanceFleet(ctx, "j", nil); return err },
		"ModifyInstanceFleet":        func(m *emr.Mock) error { return m.ModifyInstanceFleet(ctx, "j", nil) },
	} {
		if err := call(m); err == nil {
			t.Errorf("%s(nil) succeeded", name)
		}
	}
}
