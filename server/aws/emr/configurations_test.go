package emr_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
)

// TestSDKClusterConfigurationsRoundTrip checks DescribeCluster returns the
// application configurations RunJobFlow was given.
func TestSDKClusterConfigurationsRoundTrip(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	out, err := c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("spark"), Instances: &emrtypes.JobFlowInstancesConfig{},
		Configurations: []emrtypes.Configuration{{
			Classification: aws.String("spark-defaults"), Properties: map[string]string{"spark.executor.memory": "4g"},
			Configurations: []emrtypes.Configuration{{Classification: aws.String("export")}},
		}},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	desc, err := c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: out.JobFlowId})
	if err != nil || len(desc.Cluster.Configurations) != 1 {
		t.Fatalf("DescribeCluster = %+v, %v; want one configuration", desc, err)
	}

	got := desc.Cluster.Configurations[0]
	if aws.ToString(got.Classification) != "spark-defaults" || got.Properties["spark.executor.memory"] != "4g" ||
		len(got.Configurations) != 1 {
		t.Fatalf("configuration = %+v", got)
	}
}

func yarnSite(props map[string]string) []emrtypes.Configuration {
	return []emrtypes.Configuration{{Classification: aws.String("yarn-site"), Properties: props}}
}

// groupOf returns the cluster's instance group with the given id.
func groupOf(t *testing.T, c *emr.Client, cluster, id *string) emrtypes.InstanceGroup {
	t.Helper()

	out, err := c.ListInstanceGroups(context.Background(), &emr.ListInstanceGroupsInput{ClusterId: cluster})
	if err != nil {
		t.Fatalf("ListInstanceGroups: %v", err)
	}

	for i := range out.InstanceGroups {
		if id == nil || aws.ToString(out.InstanceGroups[i].Id) == *id {
			return out.InstanceGroups[i]
		}
	}

	t.Fatalf("no instance group %q in %+v", aws.ToString(id), out.InstanceGroups)

	return emrtypes.InstanceGroup{}
}

// wantYarnSite checks the group's configuration, the one last applied and
// their version.
func wantYarnSite(t *testing.T, step string, g *emrtypes.InstanceGroup, version int64, want map[string]string) {
	t.Helper()

	for name, got := range map[string][]emrtypes.Configuration{
		"Configurations": g.Configurations, "LastSuccessfullyAppliedConfigurations": g.LastSuccessfullyAppliedConfigurations,
	} {
		if len(got) != 1 || aws.ToString(got[0].Classification) != "yarn-site" || !reflect.DeepEqual(got[0].Properties, want) {
			t.Errorf("%s: %s = %+v, want yarn-site with %v", step, name, got, want)
		}
	}

	if g.ConfigurationsVersion == nil || *g.ConfigurationsVersion != version ||
		aws.ToInt64(g.LastSuccessfullyAppliedConfigurationsVersion) != version {
		t.Errorf("%s: versions = %v and %v, want %d", step, g.ConfigurationsVersion,
			g.LastSuccessfullyAppliedConfigurationsVersion, version)
	}
}

func TestSDKInstanceGroupConfigurationsRoundTrip(t *testing.T) {
	c, ctx := newEMRClient(t), context.Background()

	run, err := c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("yarn"), Instances: &emrtypes.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
			InstanceGroups: []emrtypes.InstanceGroupConfig{{
				InstanceRole: emrtypes.InstanceRoleTypeMaster, InstanceType: aws.String("m5.xlarge"), InstanceCount: aws.Int32(1),
				Configurations: yarnSite(map[string]string{"a": "1"}),
			}},
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	g := groupOf(t, c, run.JobFlowId, nil)
	wantYarnSite(t, "RunJobFlow", &g, 0, map[string]string{"a": "1"})

	added, err := c.AddInstanceGroups(ctx, &emr.AddInstanceGroupsInput{
		JobFlowId: run.JobFlowId, InstanceGroups: []emrtypes.InstanceGroupConfig{{
			InstanceRole: emrtypes.InstanceRoleTypeTask, InstanceType: aws.String("m5.xlarge"), InstanceCount: aws.Int32(1),
			Configurations: yarnSite(map[string]string{"b": "2"}),
		}},
	})
	if err != nil {
		t.Fatalf("AddInstanceGroups: %v", err)
	}

	id := aws.String(added.InstanceGroupIds[0])
	g = groupOf(t, c, run.JobFlowId, id)
	wantYarnSite(t, "AddInstanceGroups", &g, 0, map[string]string{"b": "2"})

	modify := func(in emrtypes.InstanceGroupModifyConfig) error {
		in.InstanceGroupId = id
		_, err := c.ModifyInstanceGroups(ctx, &emr.ModifyInstanceGroupsInput{
			ClusterId: run.JobFlowId, InstanceGroups: []emrtypes.InstanceGroupModifyConfig{in},
		})

		return err
	}

	if err := modify(emrtypes.InstanceGroupModifyConfig{
		ReconfigurationType: emrtypes.ReconfigurationTypeMerge, Configurations: yarnSite(map[string]string{"c": "3"}),
	}); err != nil {
		t.Fatalf("merge: %v", err)
	}

	g = groupOf(t, c, run.JobFlowId, id)
	wantYarnSite(t, "merge", &g, 1, map[string]string{"b": "2", "c": "3"})

	// Overwrite is the default, and one request may also resize the group.
	if err := modify(emrtypes.InstanceGroupModifyConfig{
		InstanceCount: aws.Int32(2), Configurations: yarnSite(map[string]string{"d": "4"}),
	}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}

	g = groupOf(t, c, run.JobFlowId, id)
	wantYarnSite(t, "overwrite", &g, 2, map[string]string{"d": "4"})

	if aws.ToInt32(g.RunningInstanceCount) != 2 {
		t.Errorf("running instances = %d, want 2", aws.ToInt32(g.RunningInstanceCount))
	}

	// A resize leaves the configuration alone; an empty list deletes it.
	if err := modify(emrtypes.InstanceGroupModifyConfig{InstanceCount: aws.Int32(1)}); err != nil {
		t.Fatalf("resize: %v", err)
	}

	g = groupOf(t, c, run.JobFlowId, id)
	wantYarnSite(t, "resize", &g, 2, map[string]string{"d": "4"})

	if err := modify(emrtypes.InstanceGroupModifyConfig{Configurations: []emrtypes.Configuration{}}); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if g = groupOf(t, c, run.JobFlowId, id); len(g.Configurations) != 0 || aws.ToInt64(g.ConfigurationsVersion) != 3 {
		t.Errorf("after an empty list: %+v version %v, want none at version 3", g.Configurations, g.ConfigurationsVersion)
	}

	if err := modify(emrtypes.InstanceGroupModifyConfig{ReconfigurationType: "REPLACE", Configurations: yarnSite(nil)}); err == nil {
		t.Error("an unknown ReconfigurationType was accepted")
	}
}
