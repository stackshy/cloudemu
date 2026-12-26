package alloydb

import (
	"context"
	"reflect"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestDatabaseFlagsUpdateAndSecondaryCopy(t *testing.T) {
	m, ctx := newPolicyCluster(t), context.Background()
	sent := map[string]string{"max_connections": "500", "log_statement": "ddl"}

	_, err := m.CreateAlloyDBInstance(ctx, rdsdriver.AlloyDBInstanceConfig{ClusterID: "c1", ID: "i1", DatabaseFlags: sent})
	requireNoError(t, err)

	sent["max_connections"] = "caller mutation"

	_, err = m.CreateSecondaryCluster(ctx, rdsdriver.SecondaryClusterConfig{ID: "c2", PrimaryCluster: "c1"})
	requireNoError(t, err)

	_, err = m.CreateAlloyDBInstance(ctx, rdsdriver.AlloyDBInstanceConfig{
		ClusterID: "c2", ID: "i2", InstanceType: instanceTypeSecondary, DatabaseFlags: map[string]string{"log_statement": "all"},
	})
	requireNoError(t, err)

	wantFlags := func(cluster, instance string, want map[string]string) {
		t.Helper()

		info, err := m.AlloyDBInstanceInfo(ctx, cluster, instance)
		requireNoError(t, err)

		if !reflect.DeepEqual(info.DatabaseFlags, want) {
			t.Errorf("%s/%s flags = %v, want %v", cluster, instance, info.DatabaseFlags, want)
		}
	}

	// A secondary starts with the primary's flags, overridden by its own.
	wantFlags("c2", "i2", map[string]string{"max_connections": "500", "log_statement": "all"})

	_, err = m.ModifyInstance(ctx, "c1/i1", rdsdriver.ModifyInstanceInput{Tags: map[string]string{"a": "b"}})
	requireNoError(t, err)
	wantFlags("c1", "i1", map[string]string{"max_connections": "500", "log_statement": "ddl"})

	_, err = m.ModifyInstance(ctx, "c1/i1", rdsdriver.ModifyInstanceInput{DatabaseFlags: map[string]string{}})
	requireNoError(t, err)
	wantFlags("c1", "i1", map[string]string{})
}
