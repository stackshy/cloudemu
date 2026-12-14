package rds

import (
	"context"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestCreateInstanceDefaultParameterGroup verifies real RDS's behavior of
// assigning the account-default "default.<family>" DB parameter group when the
// caller supplies none, while an explicit group is preserved.
func TestCreateInstanceDefaultParameterGroup(t *testing.T) {
	tests := []struct {
		name       string
		engine     string
		version    string
		paramGroup string
		want       string
	}{
		{name: "mysql default", engine: "mysql", want: "default.mysql8.0"},
		{name: "postgres default version is 15.x", engine: "postgres", want: "default.postgres15"},
		{name: "postgres 15.4", engine: "postgres", version: "15.4", want: "default.postgres15"},
		{name: "postgres 16.1", engine: "postgres", version: "16.1", want: "default.postgres16"},
		{name: "postgres 14.9", engine: "postgres", version: "14.9", want: "default.postgres14"},
		{name: "mysql 5.7", engine: "mysql", version: "5.7.44", want: "default.mysql5.7"},
		{name: "mariadb 10.6", engine: "mariadb", version: "10.6.14", want: "default.mariadb10.6"},
		{name: "aurora-postgresql 16.1", engine: "aurora-postgresql", version: "16.1", want: "default.aurora-postgresql16"},
		{name: "aurora-mysql default", engine: "aurora-mysql", want: "default.aurora-mysql8.0"},
		{name: "explicit preserved", engine: "mysql", paramGroup: "custom-pg", want: "custom-pg"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			inst, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{
				ID:                   "db1",
				Engine:               tc.engine,
				EngineVersion:        tc.version,
				DBParameterGroupName: tc.paramGroup,
			})
			requireNoError(t, err)
			assertEqual(t, tc.want, inst.DBParameterGroupName)

			got, err := m.DescribeInstances(context.Background(), []string{"db1"})
			requireNoError(t, err)
			assertEqual(t, tc.want, got[0].DBParameterGroupName)
		})
	}
}

// TestCreateInstanceDefaultAvailabilityZone verifies real RDS's behavior of
// placing a single-AZ instance in an Availability Zone (reported on Describe),
// while a Multi-AZ instance's primary AZ is RDS-chosen and left unset and an
// explicit AZ is preserved.
func TestCreateInstanceDefaultAvailabilityZone(t *testing.T) {
	tests := []struct {
		name    string
		multiAZ bool
		az      string
		want    string
	}{
		{name: "single-AZ defaults to first zone", want: "us-east-1a"},
		{name: "explicit AZ preserved", az: "us-east-1c", want: "us-east-1c"},
		{name: "multi-AZ leaves primary unset", multiAZ: true, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			inst, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{
				ID:               "db1",
				Engine:           "mysql",
				MultiAZ:          tc.multiAZ,
				AvailabilityZone: tc.az,
			})
			requireNoError(t, err)
			assertEqual(t, tc.want, inst.AvailabilityZone)
		})
	}
}

// TestCreateClusterDefaultParameterGroup checks a cluster gets the default
// cluster parameter group of its engine version's family.
func TestCreateClusterDefaultParameterGroup(t *testing.T) {
	m := newTestMock()

	c, err := m.CreateCluster(context.Background(), rdsdriver.ClusterConfig{
		ID: "c1", Engine: "aurora-postgresql", EngineVersion: "16.1",
	})
	requireNoError(t, err)
	assertEqual(t, "default.aurora-postgresql16", c.DBClusterParameterGroupName)

	c2, err := m.CreateCluster(context.Background(), rdsdriver.ClusterConfig{
		ID: "c2", Engine: "aurora-postgresql", EngineVersion: "15.4", DBClusterParameterGroupName: "mine",
	})
	requireNoError(t, err)
	assertEqual(t, "mine", c2.DBClusterParameterGroupName)
}

// TestRestoreDefaultParameterGroupFollowsVersion checks a snapshot restore gets
// the default group of the snapshot's engine version, not a per-engine constant.
func TestRestoreDefaultParameterGroupFollowsVersion(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "src", Engine: "postgres", EngineVersion: "14.9"})
	requireNoError(t, err)
	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "src"})
	requireNoError(t, err)

	got, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{SnapshotID: "snap", NewInstanceID: "dst"})
	requireNoError(t, err)
	assertEqual(t, "default.postgres14", got.DBParameterGroupName)
}
