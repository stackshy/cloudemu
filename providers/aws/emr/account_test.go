package emr_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func scalingPolicy() *driver.AutoScalingPolicy {
	return &driver.AutoScalingPolicy{
		Constraints: &driver.ScalingConstraints{MinCapacity: ptr(int32(1)), MaxCapacity: ptr(int32(5))},
		Rules: []driver.ScalingRule{{
			Name: ptr("out"),
			Action: &driver.ScalingAction{SimpleScalingPolicyConfiguration: &driver.SimpleScalingPolicyConfiguration{
				ScalingAdjustment: ptr(int32(1)),
			}},
			Trigger: &driver.ScalingTrigger{CloudWatchAlarmDefinition: &driver.CloudWatchAlarmDefinition{
				ComparisonOperator: "LESS_THAN", MetricName: ptr("YARNMemoryAvailablePercentage"),
				Period: ptr(int32(300)), Threshold: ptr(15.0),
				Dimensions: []driver.MetricDimension{{Key: ptr("JobFlowId"), Value: ptr("${emr.clusterId}")}},
			}},
		}},
	}
}

func TestAutoScalingPolicy(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, true)
	groups, _ := m.ListInstanceGroups(t.Context(), c.ID)
	master, core := groups[0].ID, groups[1].ID

	_, g, err := m.PutAutoScalingPolicy(t.Context(), c.ID, core, scalingPolicy())
	if err != nil {
		t.Fatal(err)
	}

	alarm := g.AutoScaling.Rules[0].Trigger.CloudWatchAlarmDefinition
	if *alarm.Dimensions[0].Value != c.ID || *alarm.Namespace != "AWS/ElasticMapReduce" || alarm.Statistic != "AVERAGE" ||
		*alarm.EvaluationPeriods != 1 {
		t.Errorf("alarm: %+v", alarm)
	}

	// The result does not alias the store.
	*alarm.Threshold = 99

	groups, _ = m.ListInstanceGroups(t.Context(), c.ID)
	if got := *groups[1].AutoScaling.Rules[0].Trigger.CloudWatchAlarmDefinition.Threshold; got != 15 {
		t.Errorf("stored threshold = %v", got)
	}

	if _, _, err := m.PutAutoScalingPolicy(t.Context(), c.ID, master, scalingPolicy()); err == nil {
		t.Error("policy accepted on the MASTER group")
	}

	bad := scalingPolicy()
	bad.Constraints.MinCapacity = ptr(int32(9))

	if _, _, err := m.PutAutoScalingPolicy(t.Context(), c.ID, core, bad); err == nil {
		t.Error("min above max accepted")
	}

	for name, breakIt := range map[string]func(*driver.AutoScalingPolicy){
		"no constraints": func(p *driver.AutoScalingPolicy) { p.Constraints = nil },
		"no rules":       func(p *driver.AutoScalingPolicy) { p.Rules = nil },
		"no name":        func(p *driver.AutoScalingPolicy) { p.Rules[0].Name = nil },
		"no action":      func(p *driver.AutoScalingPolicy) { p.Rules[0].Action = nil },
		"no trigger":     func(p *driver.AutoScalingPolicy) { p.Rules[0].Trigger = nil },
		"bad operator": func(p *driver.AutoScalingPolicy) {
			p.Rules[0].Trigger.CloudWatchAlarmDefinition.ComparisonOperator = "X"
		},
	} {
		p := scalingPolicy()
		breakIt(p)

		if _, _, err := m.PutAutoScalingPolicy(t.Context(), c.ID, core, p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	if err := m.RemoveAutoScalingPolicy(t.Context(), c.ID, core); err != nil {
		t.Fatal(err)
	}

	groups, _ = m.ListInstanceGroups(t.Context(), c.ID)
	if groups[1].AutoScaling != nil {
		t.Error("policy still attached")
	}

	if err := m.RemoveAutoScalingPolicy(t.Context(), c.ID, "ig-NOPE"); err == nil {
		t.Error("unknown group accepted")
	}
}

func TestManagedScalingPolicy(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, true)

	if p, err := m.GetManagedScalingPolicy(t.Context(), c.ID); err != nil || p != nil {
		t.Errorf("before put: %+v, %v", p, err)
	}

	limits := func(unit string, lo, hi int32) *driver.ManagedScalingPolicy {
		return &driver.ManagedScalingPolicy{ComputeLimits: &driver.ComputeLimits{
			UnitType: unit, MinimumCapacityUnits: &lo, MaximumCapacityUnits: &hi,
		}}
	}

	if err := m.PutManagedScalingPolicy(t.Context(), c.ID, limits("Instances", 2, 10)); err != nil {
		t.Fatal(err)
	}

	p, err := m.GetManagedScalingPolicy(t.Context(), c.ID)
	if err != nil || *p.ComputeLimits.MaximumCapacityUnits != 10 {
		t.Errorf("get: %+v, %v", p, err)
	}

	index := limits("Instances", 1, 2)
	index.UtilizationPerformanceIndex = ptr(int32(50))

	for name, bad := range map[string]*driver.ManagedScalingPolicy{
		"nil": nil, "min above max": limits("Instances", 5, 2), "bad unit": limits("Nodes", 1, 2),
		"no unit": limits("", 1, 2), "index without ADVANCED": index,
	} {
		if err := m.PutManagedScalingPolicy(t.Context(), c.ID, bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	if err := m.RemoveManagedScalingPolicy(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}

	if p, _ := m.GetManagedScalingPolicy(t.Context(), c.ID); p != nil {
		t.Error("policy still set")
	}

	old, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: ptr("old"), ReleaseLabel: ptr("emr-5.29.0"), Instances: &driver.JobFlowInstancesConfig{},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := m.PutManagedScalingPolicy(t.Context(), old.ID, limits("Instances", 1, 2)); err == nil {
		t.Error("managed scaling accepted on emr-5.29.0")
	}
}

func TestBlockPublicAccess(t *testing.T) {
	m, _ := newMock(t, false)

	got := must(m.GetBlockPublicAccessConfiguration(t.Context()))
	if r := got.Configuration.PermittedPublicSecurityGroupRuleRanges; !*got.Configuration.BlockPublicSecurityGroupRules ||
		len(r) != 1 || *r[0].MinRange != 22 || *r[0].MaxRange != 22 {
		t.Errorf("default: %+v", got)
	}

	put := func(block *bool, ranges ...driver.PortRange) error {
		return m.PutBlockPublicAccessConfiguration(t.Context(), &driver.BlockPublicAccessConfiguration{
			BlockPublicSecurityGroupRules: block, PermittedPublicSecurityGroupRuleRanges: ranges,
		})
	}

	if err := put(ptr(true), driver.PortRange{MinRange: ptr(int32(443))}); err != nil {
		t.Fatal(err)
	}

	got = must(m.GetBlockPublicAccessConfiguration(t.Context()))
	if r := got.Configuration.PermittedPublicSecurityGroupRuleRanges; len(r) != 1 || *r[0].MaxRange != 443 {
		t.Errorf("after put: %+v", r)
	}

	if put(nil) == nil || put(ptr(true), driver.PortRange{MinRange: ptr(int32(9)), MaxRange: ptr(int32(1))}) == nil ||
		put(ptr(true), driver.PortRange{MinRange: ptr(int32(1)), MaxRange: ptr(int32(70000))}) == nil {
		t.Error("invalid configuration accepted")
	}
}

func TestReleaseLabels(t *testing.T) {
	m, _ := newMock(t, false)

	all := labels(t, m, driver.ReleaseLabelFilter{})
	if len(all) < 150 || !strings.HasPrefix(all[0], "emr-7.") || !slices.Contains(all, "emr-6.15.0") {
		t.Fatalf("%d labels, first %s", len(all), all[0])
	}

	for _, l := range labels(t, m, driver.ReleaseLabelFilter{Prefix: "emr-5"}) {
		if !strings.HasPrefix(l, "emr-5.") {
			t.Errorf("prefix filter returned %s", l)
		}
	}

	if got := labels(t, m, driver.ReleaseLabelFilter{Application: "spark@3.4.1"}); !slices.Contains(got, "emr-6.15.0") ||
		slices.Contains(got, "emr-6.10.0") {
		t.Errorf("spark@3.4.1: %v", got)
	}

	if got := labels(t, m, driver.ReleaseLabelFilter{Application: "Trino", Prefix: "emr-5"}); len(got) != 0 {
		t.Errorf("Trino on 5.x: %v", got)
	}
}

func TestSupportedInstanceTypes(t *testing.T) {
	m, _ := newMock(t, false)

	find := func(m *emr.Mock, release, name string) *driver.SupportedInstanceType {
		t.Helper()

		types := everyPage(t, func(marker string) ([]driver.SupportedInstanceType, string, error) {
			return m.ListSupportedInstanceTypes(t.Context(), release, marker)
		})

		for i := range types {
			if types[i].Type == name {
				return &types[i]
			}
		}

		return nil
	}

	x := find(m, "emr-6.15.0", "m5.xlarge")
	if x == nil || x.MemoryGB != 16 || x.VCPU != 4 || !x.EbsStorageOnly || x.Architecture != "X86_64" ||
		x.InstanceFamilyID != "m5" || !x.EbsOptimizedByDefault {
		t.Errorf("m5.xlarge: %+v", x)
	}

	if d := find(m, "emr-6.15.0", "m5d.2xlarge"); d == nil || d.NumberOfDisks != 1 || d.StorageGB != 300 || d.EbsStorageOnly {
		t.Errorf("m5d.2xlarge: %+v", d)
	}

	if g := find(m, "emr-6.15.0", "m6g.xlarge"); g == nil || g.Architecture != "AARCH64" {
		t.Errorf("m6g.xlarge: %+v", g)
	}

	if find(m, "emr-5.10.0", "m5.xlarge") != nil {
		t.Error("m5.xlarge listed for emr-5.10.0, which predates it")
	}

	if find(m, "emr-5.10.0", "m4.large") == nil {
		t.Error("previous generation type missing")
	}

	for _, bad := range []string{"", "emr-9.9.9", "nope"} {
		if _, _, err := m.ListSupportedInstanceTypes(t.Context(), bad, ""); err == nil {
			t.Errorf("release %q accepted", bad)
		}
	}
}

func newStudio(t *testing.T, m *emr.Mock) *driver.Studio {
	t.Helper()

	s, err := m.CreateStudio(t.Context(), &driver.CreateStudioInput{
		CreateStudioSettings: driver.CreateStudioSettings{
			Name: "s", AuthMode: "SSO", VpcID: "vpc-1", SubnetIDs: []string{"a", "b"}, ServiceRole: "r", UserRole: "u",
			WorkspaceSecurityGroupID: "sg-1", EngineSecurityGroupID: "sg-2", DefaultS3Location: "s3://b",
		},
		Tags: []driver.TagInput{{Key: ptr("k"), Value: ptr("v")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestStudioLifecycle(t *testing.T) {
	m, _ := newMock(t, false)
	s := newStudio(t, m)

	if err := m.UpdateStudio(t.Context(), &driver.UpdateStudioInput{StudioID: s.ID, Name: ptr("n"), SubnetIDs: []string{"b", "a", "c"}}); err != nil {
		t.Fatal(err)
	}

	if err := m.AddTags(t.Context(), s.ID, []driver.TagInput{{Key: ptr("x"), Value: ptr("y")}}); err != nil {
		t.Fatal(err)
	}

	if err := m.RemoveTags(t.Context(), s.ID, []string{"k"}); err != nil {
		t.Fatal(err)
	}

	got, err := m.DescribeStudio(t.Context(), s.ID)
	if err != nil || got.Name != "n" || len(got.SubnetIDs) != 3 || got.DefaultS3Location != "s3://b" ||
		len(got.Tags) != 1 || got.Tags[0].Key != "x" {
		t.Errorf("studio: %+v, %v", got, err)
	}

	for name, subnets := range map[string][]string{"drops one": {"a"}, "six": {"a", "b", "c", "d", "e", "f"}} {
		if err := m.UpdateStudio(t.Context(), &driver.UpdateStudioInput{StudioID: s.ID, SubnetIDs: subnets}); err == nil {
			t.Errorf("subnets %s accepted", name)
		}
	}

	id := &driver.StudioSessionMappingInput{
		StudioID: s.ID, IdentityType: "USER", IdentityName: "alice", SessionPolicyArn: "arn:aws:iam::1:policy/a",
	}
	if err := m.CreateStudioSessionMapping(t.Context(), id); err != nil {
		t.Fatal(err)
	}

	if err := m.CreateStudioSessionMapping(t.Context(), id); err == nil {
		t.Error("duplicate mapping accepted")
	}

	id.SessionPolicyArn = "arn:aws:iam::1:policy/b"
	if err := m.UpdateStudioSessionMapping(t.Context(), id); err != nil {
		t.Fatal(err)
	}

	if sm, err := m.GetStudioSessionMapping(t.Context(), id); err != nil || sm.SessionPolicyArn != id.SessionPolicyArn {
		t.Errorf("mapping: %+v, %v", sm, err)
	}

	if l, _, err := m.ListStudioSessionMappings(t.Context(), driver.StudioSessionMappingFilter{StudioID: s.ID, IdentityType: "GROUP"}); err != nil || len(l) != 0 {
		t.Errorf("GROUP mappings: %v, %v", l, err)
	}

	// Deleting a Studio takes its mappings with it.
	if err := m.DeleteStudio(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}

	if l, _, _ := m.ListStudioSessionMappings(t.Context(), driver.StudioSessionMappingFilter{}); len(l) != 0 || len(firstPage(m.ListStudios(t.Context(), ""))) != 0 {
		t.Errorf("left behind: %v", l)
	}

	if err := m.DeleteStudio(t.Context(), s.ID); err == nil || !strings.Contains(err.Error(), "Studio does not exist") {
		t.Errorf("second delete: %v", err)
	}
}

func notebookInput(clusterID string) *driver.StartNotebookExecutionInput {
	return &driver.StartNotebookExecutionInput{
		ServiceRole: "r", RelativePath: "n.ipynb",
		NotebookExecutionSettings: driver.NotebookExecutionSettings{
			EditorID: "e-1", ExecutionEngine: &driver.ExecutionEngine{ID: clusterID},
		},
	}
}

func TestNotebookExecutions(t *testing.T) {
	m, clock := newMock(t, true)
	c := launch(t, m, true)

	n, err := m.StartNotebookExecution(t.Context(), notebookInput(c.ID))
	if err != nil || n.Status != "START_PENDING" {
		t.Fatalf("start: %+v, %v", n, err)
	}

	for _, want := range []string{"STARTING", "RUNNING", "FINISHING", "FINISHED"} {
		clock.Advance(time.Second)

		if got, _ := m.DescribeNotebookExecution(t.Context(), n.ID); got.Status != want {
			t.Errorf("status = %s, want %s", got.Status, want)
		}
	}

	if err := m.StopNotebookExecution(t.Context(), n.ID); err == nil {
		t.Error("stopped a finished execution")
	}

	second, _ := m.StartNotebookExecution(t.Context(), notebookInput(c.ID))
	if err := m.StopNotebookExecution(t.Context(), second.ID); err != nil {
		t.Fatal(err)
	}

	// Executions survive a snapshot in the middle of stopping.
	raw, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := emr.New(&config.Options{Clock: clock})
	if err := dst.Restore(t.Context(), raw); err != nil {
		t.Fatal(err)
	}

	clock.Advance(2 * time.Second)

	if got := firstPage(dst.ListNotebookExecutions(t.Context(), driver.NotebookExecutionFilter{Status: "STOPPED"}, "")); len(got) != 1 ||
		got[0].ID != second.ID || got[0].End == nil {
		t.Errorf("stopped: %+v", got)
	}

	clock.Advance(31 * 24 * time.Hour)

	if got := firstPage(m.ListNotebookExecutions(t.Context(), driver.NotebookExecutionFilter{}, "")); len(got) != 0 {
		t.Errorf("default window returned %d old executions", len(got))
	}

	if _, err := m.StartNotebookExecution(t.Context(), notebookInput("j-NOPE")); err == nil {
		t.Error("unknown cluster accepted")
	}

	bad := notebookInput(c.ID)
	bad.RelativePath = ""

	if _, err := m.StartNotebookExecution(t.Context(), bad); err == nil {
		t.Error("execution without a notebook accepted")
	}

	def, _ := newMock(t, false)
	dc := launch(t, def, true)

	if n, err := def.StartNotebookExecution(t.Context(), notebookInput(dc.ID)); err != nil || n.Status != "FINISHED" {
		t.Errorf("default mode: %+v, %v", n, err)
	}
}

func TestAccountStateSurvivesSnapshot(t *testing.T) {
	m, clock := newMock(t, false)
	s := newStudio(t, m)

	if err := m.CreateStudioSessionMapping(t.Context(), &driver.StudioSessionMappingInput{
		StudioID: s.ID, IdentityType: "GROUP", IdentityID: "g-1", SessionPolicyArn: "arn:p",
	}); err != nil {
		t.Fatal(err)
	}

	if err := m.PutBlockPublicAccessConfiguration(t.Context(), &driver.BlockPublicAccessConfiguration{
		BlockPublicSecurityGroupRules: ptr(false),
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := emr.New(&config.Options{Clock: clock})
	if err := dst.Restore(t.Context(), raw); err != nil {
		t.Fatal(err)
	}

	if l, _, _ := dst.ListStudioSessionMappings(t.Context(), driver.StudioSessionMappingFilter{StudioID: s.ID}); len(l) != 1 || len(firstPage(dst.ListStudios(t.Context(), ""))) != 1 {
		t.Errorf("mappings: %v", l)
	}

	if *must(dst.GetBlockPublicAccessConfiguration(t.Context())).Configuration.BlockPublicSecurityGroupRules {
		t.Error("block public access setting lost")
	}
}
