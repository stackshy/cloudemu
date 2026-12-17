package rds

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// The expected families are the DBParameterGroupFamily values RDS reports in
// DescribeDBEngineVersions.
func TestFamilyForVersionEditions(t *testing.T) {
	cases := []struct{ engine, version, want string }{
		{"postgres", "15.4", "postgres15"},
		{"postgres", "9.6.22", "postgres9.6"},
		{"mysql", "5.7.44", "mysql5.7"},
		{"aurora-mysql", "8.0.mysql_aurora.3.05.2", "aurora-mysql8.0"},
		{"oracle-ee", "19.0.0.0.ru-2024-01.rur-2024-01.r1", "oracle-ee-19"},
		{"oracle-se2-cdb", "21.0.0.0.ru-2024-01.rur-2024-01.r1", "oracle-se2-cdb-21"},
		{"sqlserver-ee", "15.00.4236.7.v1", "sqlserver-ee-15.0"},
		{"sqlserver-ex", "16.00.4095.4.v1", "sqlserver-ex-16.0"},
		{"db2-ae", "11.5.9.0.sb00000000.r1", "db2-ae-11.5"},
		{"neptune", "1.1.1.0", "neptune1"},
		{"neptune", "1.2.1.0", "neptune1.2"},
		{"neptune", "1.3.1.0", "neptune1.3"},
		{"custom-oracle-ee", "19.my_cev1", ""},
		{"oracle-ee", "", ""},
	}

	for _, tc := range cases {
		if got := familyForVersion(tc.engine, tc.version); got != tc.want {
			t.Errorf("familyForVersion(%s, %s) = %q, want %q", tc.engine, tc.version, got, tc.want)
		}
	}
}

func TestIsKnownFamily(t *testing.T) {
	for _, fam := range []string{"postgres15", "mysql8.0", "aurora-postgresql16", "oracle-ee-19",
		"sqlserver-ee-15.0", "db2-se-11.5", "neptune1", "neptune1.3", "docdb5.0"} {
		if !isKnownFamily(fam) {
			t.Errorf("isKnownFamily(%q) = false, want true", fam)
		}
	}

	for _, fam := range []string{"bogus", "postgres16.2", "postgres-16", "neptune1.1", ""} {
		if isKnownFamily(fam) {
			t.Errorf("isKnownFamily(%q) = true, want false", fam)
		}
	}
}

func TestDefaultGroupForEditionEngines(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cases := []struct{ id, engine, version, want string }{
		{"ora", "oracle-ee", "19.0.0.0.ru-2024-01.rur-2024-01.r1", "default.oracle-ee-19"},
		{"ss", "sqlserver-ee", "15.00.4236.7.v1", "default.sqlserver-ee-15.0"},
		{"db2", "db2-ae", "11.5.9.0.sb00000000.r1", "default.db2-ae-11.5"},
	}

	for _, tc := range cases {
		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: tc.id, Engine: tc.engine, EngineVersion: tc.version, MasterUsername: "admin",
		})
		requireNoError(t, err)
		assertEqual(t, tc.want, inst.DBParameterGroupName)
	}

	cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "nep", Engine: "neptune", EngineVersion: "1.1.1.0"})
	requireNoError(t, err)
	assertEqual(t, "default.neptune1", cl.DBClusterParameterGroupName)
}

func TestDescribeEngineVersionsFamilyFollowsVersion(t *testing.T) {
	m := newTestMock()

	got, err := m.DescribeDBEngineVersions(context.Background(), "postgres", "15.4")
	requireNoError(t, err)

	if len(got) != 1 {
		t.Fatalf("got %d versions, want 1", len(got))
	}

	assertEqual(t, "postgres15", got[0].DBParameterGroupFamily)
}

func TestDescribeParameterGroupsListsReferencedDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "admin",
	})
	requireNoError(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "ap", Engine: "aurora-postgresql", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "custom", Family: "postgres15"})
	requireNoError(t, err)

	all, err := m.DescribeDBParameterGroups(ctx, nil)
	requireNoError(t, err)

	if len(all) != 2 || all[0].Name != "custom" || all[1].Name != "default.postgres15" {
		t.Fatalf("DescribeDBParameterGroups = %+v, want custom and default.postgres15", all)
	}

	assertEqual(t, "postgres15", all[1].Family)

	clusterAll, err := m.DescribeDBClusterParameterGroups(ctx, nil)
	requireNoError(t, err)

	if len(clusterAll) != 1 || clusterAll[0].Name != "default.aurora-postgresql15" {
		t.Fatalf("DescribeDBClusterParameterGroups = %+v, want default.aurora-postgresql15", clusterAll)
	}

	named, err := m.DescribeDBParameterGroups(ctx, []string{"default.mysql8.0"})
	requireNoError(t, err)
	assertEqual(t, "mysql8.0", named[0].Family)

	_, err = m.DescribeDBParameterGroups(ctx, []string{"default.bogus"})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("default.bogus: want NotFound, got %v", err)
	}

	_, err = m.DescribeDBClusterParameterGroups(ctx, []string{"default.aurora-mysql8.0"})
	requireNoError(t, err)
}

func TestModifyDefaultParameterGroupRejected(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	params := []rdsdriver.Parameter{{Name: "work_mem", Value: "8192"}}

	_, err := m.ModifyDBParameterGroup(ctx, "default.postgres15", params)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("modify default group: want InvalidArgument, got %v", err)
	}

	_, err = m.ModifyDBClusterParameterGroup(ctx, "default.aurora-postgresql15", params)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("modify default cluster group: want InvalidArgument, got %v", err)
	}

	_, err = m.ResetDBParameterGroup(ctx, "missing", nil, true)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("reset missing group: want NotFound, got %v", err)
	}
}

func TestParameterGroupFamilyMismatchRejected(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "my-mysql", Family: "mysql8.0"})
	requireNoError(t, err)

	_, err = m.CreateDBClusterParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "my-amysql", Family: "aurora-mysql8.0"})
	requireNoError(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "bad", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "admin", DBParameterGroupName: "my-mysql",
	})
	requireCombination(t, err)

	if _, ok := m.instances.Get("bad"); ok {
		t.Fatal("rejected instance was stored")
	}

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "bad2", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "admin", DBParameterGroupName: "default.postgres16",
	})
	requireCombination(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "badc", Engine: "aurora-postgresql", EngineVersion: "15.4", DBClusterParameterGroupName: "my-amysql",
	})
	requireCombination(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "admin",
	})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{DBParameterGroupName: "my-mysql", ApplyImmediately: true})
	requireCombination(t, err)

	got, _ := m.DescribeInstances(ctx, []string{"pg"})
	assertEqual(t, "default.postgres15", got[0].DBParameterGroupName)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "ap", Engine: "aurora-postgresql", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.ModifyCluster(ctx, "ap", rdsdriver.ModifyInstanceInput{DBClusterParameterGroupName: "my-amysql"})
	requireCombination(t, err)

	// A custom group of the right family is accepted.
	_, err = m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "my-pg", Family: "postgres15"})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{DBParameterGroupName: "my-pg", ApplyImmediately: true})
	requireNoError(t, err)
}

func TestClusterDefaultVersionAndMemberInheritance(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "nover", Engine: "aurora-postgresql"})
	requireNoError(t, err)
	assertEqual(t, "15.4", cl.EngineVersion)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "c16", Engine: "aurora-postgresql", EngineVersion: "16.1"})
	requireNoError(t, err)

	member, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "c16-1", Engine: "aurora-postgresql", ClusterID: "c16", DBParameterGroupName: "default.aurora-postgresql16",
	})
	requireNoError(t, err)
	assertEqual(t, "16.1", member.EngineVersion)
}

// Only a known family names an always-present default group: default.postgres16.2
// is not a group, while default.oracle-ee-19 and default.postgres16 are.
func TestDefaultGroupNeedsKnownFamily(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, name := range []string{"default.postgres16", "default.oracle-ee-19"} {
		got, err := m.DescribeDBParameterGroups(ctx, []string{name})
		requireNoError(t, err)
		assertEqual(t, name, got[0].Name)

		_, err = m.DescribeDBParameters(ctx, name)
		requireNoError(t, err)
	}

	_, err := m.DescribeDBParameterGroups(ctx, []string{"default.postgres16.2"})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("DescribeDBParameterGroups(default.postgres16.2): want NotFound, got %v", err)
	}

	_, err = m.DescribeDBParameters(ctx, "default.postgres16.2")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("DescribeDBParameters(default.postgres16.2): want NotFound, got %v", err)
	}
}
