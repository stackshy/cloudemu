package emr_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// hadoopEnv is hadoop-env with one property and one nested export property.
func hadoopEnv(key, value string) []driver.Configuration {
	return []driver.Configuration{{
		Classification: "hadoop-env", Properties: map[string]string{key: value},
		Configurations: []driver.Configuration{{Classification: "export", Properties: map[string]string{key: value}}},
	}}
}

func masterGroup(t *testing.T, m *emr.Mock, cluster string) *driver.InstanceGroup {
	t.Helper()

	groups, err := m.ListInstanceGroups(t.Context(), cluster)
	if err != nil || len(groups) != 1 {
		t.Fatalf("ListInstanceGroups = %+v, %v; want one group", groups, err)
	}

	return groups[0]
}

func TestInstanceGroupConfigurations(t *testing.T) {
	m, ctx := emr.New(config.NewOptions()), context.Background()
	sent := hadoopEnv("a", "1")

	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{Name: ptr("groups"), Instances: &driver.JobFlowInstancesConfig{
		InstanceGroups: []driver.InstanceGroupConfigInput{{
			InstanceRole: "MASTER", InstanceType: ptr("m5.xlarge"), InstanceCount: ptr(int32(1)), Configurations: sent,
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	sent[0].Properties["a"] = "caller mutation"
	masterGroup(t, m, c.ID).Configurations[0].Properties["a"] = "result mutation"

	g := masterGroup(t, m, c.ID)
	if !reflect.DeepEqual(g.Configurations, hadoopEnv("a", "1")) || g.ConfigurationsVersion != 0 {
		t.Fatalf("created group = %+v version %d, want what was sent at version 0", g.Configurations, g.ConfigurationsVersion)
	}

	merge := driver.InstanceGroupModifyInput{
		InstanceGroupID: &g.ID, ReconfigurationType: "MERGE",
		Configurations: append(hadoopEnv("b", "2"), driver.Configuration{Classification: "yarn-site"}),
	}
	if err := m.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{merge}); err != nil {
		t.Fatal(err)
	}

	both := map[string]string{"a": "1", "b": "2"}
	merged := []driver.Configuration{
		{Classification: "hadoop-env", Properties: both, Configurations: []driver.Configuration{{Classification: "export", Properties: both}}},
		{Classification: "yarn-site"},
	}

	if g = masterGroup(t, m, c.ID); !reflect.DeepEqual(g.Configurations, merged) || g.ConfigurationsVersion != 1 {
		t.Fatalf("merged group = %+v version %d, want %+v at version 1", g.Configurations, g.ConfigurationsVersion, merged)
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := emr.New(config.NewOptions())
	if err := restored.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	// A merge after the restore starts from the restored configurations.
	merge.Configurations = hadoopEnv("b", "3")
	if err := restored.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{merge}); err != nil {
		t.Fatal(err)
	}

	g = masterGroup(t, restored, c.ID)
	if g.ConfigurationsVersion != 2 || len(g.Configurations) != 2 ||
		!reflect.DeepEqual(g.Configurations[0].Properties, map[string]string{"a": "1", "b": "3"}) {
		t.Fatalf("restored group after a merge = %+v version %d", g.Configurations, g.ConfigurationsVersion)
	}

	merge.ReconfigurationType = ""
	if err := restored.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{merge}); err != nil {
		t.Fatal(err)
	}

	if g = masterGroup(t, restored, c.ID); !reflect.DeepEqual(g.Configurations, hadoopEnv("b", "3")) {
		t.Fatalf("overwritten group = %+v, want only the last request", g.Configurations)
	}
}
