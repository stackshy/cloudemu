package emr_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestSnapshotRoundTripEMR(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	fc := config.NewFakeClock(now)
	opts := &config.Options{AccountID: "123456789012", Region: "us-east-1", Clock: fc}

	src := emr.New(opts)
	var _ snapshot.Snapshottable = src

	idle := int64(1800)
	c1, err := src.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:                  ptr("analytics"),
		ReleaseLabel:          ptr("emr-6.15.0"),
		AutoTerminationPolicy: &driver.AutoTerminationPolicy{IdleTimeout: &idle},
		Instances: &driver.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: ptr(true),
			InstanceGroups: []driver.InstanceGroupConfigInput{
				{Name: ptr("Master"), InstanceRole: "MASTER", InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(1))},
				{Name: ptr("Core"), InstanceRole: "CORE", InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(2))},
			},
		},
		Tags:  []driver.TagInput{{Key: ptr("env"), Value: ptr("prod")}},
		Steps: []driver.StepConfig{{Name: ptr("etl"), HadoopJarStep: &driver.HadoopJarStepConfig{Jar: ptr("command-runner.jar")}}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow c1: %v", err)
	}

	c2, err := src.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:      ptr("ephemeral"),
		Instances: &driver.JobFlowInstancesConfig{InstanceCount: ptr(int32(1)), MasterInstanceType: ptr("m5.large")},
	})
	if err != nil {
		t.Fatalf("RunJobFlow c2: %v", err)
	}

	fc.Advance(time.Minute)
	if err := src.TerminateJobFlows(t.Context(), []string{c2.ID}); err != nil {
		t.Fatalf("TerminateJobFlows c2: %v", err)
	}

	if _, err := src.CreateSecurityConfiguration(t.Context(), "sec-cfg", `{"EncryptionConfiguration":{}}`); err != nil {
		t.Fatalf("CreateSecurityConfiguration: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := emr.New(opts)
	// Seed extra state in dst to verify Restore replaces rather than merges.
	if _, err := dst.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:      ptr("stale"),
		Instances: &driver.JobFlowInstancesConfig{},
	}); err != nil {
		t.Fatalf("seed stale cluster: %v", err)
	}

	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	clusters, err := dst.ListClusters(t.Context(), driver.ClusterFilter{})
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}

	if len(clusters) != 2 || clusters[0].ID != c2.ID || clusters[1].ID != c1.ID {
		t.Fatalf("restored cluster order = %+v, want [%s, %s]", clusters, c2.ID, c1.ID)
	}

	gotC1, err := dst.DescribeCluster(t.Context(), c1.ID)
	if err != nil {
		t.Fatalf("DescribeCluster c1: %v", err)
	}
	if gotC1.Name != "analytics" || len(gotC1.Steps) != 1 || len(gotC1.Tags) != 1 || gotC1.Tags[0].Value != "prod" {
		t.Fatalf("restored c1 = %+v", gotC1)
	}

	policy, err := dst.GetAutoTerminationPolicy(t.Context(), c1.ID)
	if err != nil || policy.IdleTimeout == nil || *policy.IdleTimeout != 1800 {
		t.Fatalf("restored auto-termination = %+v, %v", policy, err)
	}

	// Verify group index survived restore so ModifyInstanceGroups works on c1's core group.
	groups, err := dst.ListInstanceGroups(t.Context(), c1.ID)
	if err != nil || len(groups) != 2 {
		t.Fatalf("ListInstanceGroups: %+v, %v", groups, err)
	}
	coreID := groups[1].ID
	if err := dst.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{{InstanceGroupID: &coreID, InstanceCount: ptr(int32(3))}}); err != nil {
		t.Fatalf("ModifyInstanceGroups after restore: %v", err)
	}

	sc, err := dst.DescribeSecurityConfiguration(t.Context(), "sec-cfg")
	if err != nil || sc.Config != `{"EncryptionConfiguration":{}}` {
		t.Fatalf("DescribeSecurityConfiguration: %+v, %v", sc, err)
	}

	// Verify ID counter survived restore so a newly created cluster gets a distinct ID.
	c3, err := dst.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name:      ptr("post-restore"),
		Instances: &driver.JobFlowInstancesConfig{},
	})
	if err != nil {
		t.Fatalf("RunJobFlow c3: %v", err)
	}
	if c3.ID == c1.ID || c3.ID == c2.ID {
		t.Fatalf("post-restore ID collided with restored cluster: %s", c3.ID)
	}
}

// TestSnapshotKeepsConfigurations checks a cluster's application configurations,
// nested ones included, survive a restore and are not shared with callers.
func TestSnapshotKeepsConfigurations(t *testing.T) {
	ctx := context.Background()
	opts := &config.Options{AccountID: "123456789012", Region: "us-east-1", Clock: config.NewFakeClock(time.Unix(0, 0))}
	src := emr.New(opts)

	c, err := src.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: ptr("spark"), Instances: &driver.JobFlowInstancesConfig{},
		Configurations: []driver.Configuration{{
			Classification: "spark-env",
			Configurations: []driver.Configuration{{
				Classification: "export", Properties: map[string]string{"PYSPARK_PYTHON": "python3"},
			}},
		}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	c.Configurations[0].Configurations[0].Properties["PYSPARK_PYTHON"] = "changed by the caller"

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := emr.New(opts)
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := dst.DescribeCluster(t.Context(), c.ID)
	if err != nil || len(got.Configurations) != 1 || len(got.Configurations[0].Configurations) != 1 {
		t.Fatalf("restored configurations = %+v, %v", got, err)
	}

	if v := got.Configurations[0].Configurations[0].Properties["PYSPARK_PYTHON"]; v != "python3" {
		t.Fatalf("PYSPARK_PYTHON = %q, want python3", v)
	}
}
