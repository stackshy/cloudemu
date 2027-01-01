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
		"sqlserver-ee-15.0", "db2-se-11.5", "neptune1", "neptune1.3", "docdb5.0", "postgres9.6", "mysql5.7",
		"mysql8.4", "mysql9.7", "mariadb10.6", "aurora-mysql5.7", "oracle-se2-cdb-21"} {
		if !isKnownFamily(fam) {
			t.Errorf("isKnownFamily(%q) = false, want true", fam)
		}
	}

	for _, fam := range []string{"bogus", "postgres16.2", "postgres-16", "neptune1.1", "",
		"postgres99", "mysql99.9", "mysql8.1", "oracle-ee-99", "oracle-ee19", "custom-oracle-ee-19"} {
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

	for _, name := range []string{"default.postgres16", "default.oracle-ee-19", "default.mysql9.7"} {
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

// Every version the emulator lists must have a resolvable default group.
func TestCatalogFamiliesAreKnown(t *testing.T) {
	for engine, versions := range engineVersionCatalog {
		for _, v := range versions {
			if fam := familyForVersion(engine, v); !isKnownFamily(fam) {
				t.Errorf("family %q of %s %s is not known", fam, engine, v)
			}
		}
	}
}

func TestUnknownDefaultGroupNotFound(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	requireNotFound := func(what string, err error) {
		t.Helper()

		if !cerrors.IsNotFound(err) {
			t.Fatalf("%s: want NotFound, got %v", what, err)
		}
	}

	_, err := m.DescribeDBParameterGroups(ctx, []string{"default.postgres99"})
	requireNotFound("describe", err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "bad", Engine: "postgres", EngineVersion: "15.4", DBParameterGroupName: "default.postgres99",
	})
	requireNotFound("create instance", err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "bad", Engine: "aurora-postgresql", EngineVersion: "15.4",
		DBClusterParameterGroupName: "default.aurora-postgresql99",
	})
	requireNotFound("create cluster", err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pg", Engine: "postgres", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{DBParameterGroupName: "default.postgres99"})
	requireNotFound("modify instance", err)

	// A version newer than the known majors still creates with its own default group.
	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "new", Engine: "aurora-postgresql", EngineVersion: "19.1"})
	requireNoError(t, err)
}

func TestReadReplicaParameterGroupFamily(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for name, family := range map[string]string{"my-mysql": "mysql8.0", "my-pg": "postgres15", "other-pg": "postgres15"} {
		_, err := m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: name, Family: family})
		requireNoError(t, err)
	}

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "src", Engine: "postgres", EngineVersion: "15.4", DBParameterGroupName: "my-pg",
	})
	requireNoError(t, err)

	for _, group := range []string{"my-mysql", "default.postgres16"} {
		_, err = m.CreateDBInstanceReadReplica(ctx, rdsdriver.ReadReplicaConfig{
			ID: "bad", SourceInstanceID: "src", DBParameterGroupName: group,
		})
		requireCombination(t, err)
	}

	src, _ := m.instances.Get("src")
	if m.instances.Has("bad") || len(src.ReadReplicaTargets) != 0 {
		t.Fatal("rejected replica was stored")
	}

	for id, tc := range map[string]struct{ group, want string }{
		"inherits": {"", "my-pg"},
		"custom":   {"other-pg", "other-pg"},
		"default":  {"default.postgres15", "default.postgres15"},
	} {
		rep, err := m.CreateDBInstanceReadReplica(ctx, rdsdriver.ReadReplicaConfig{
			ID: id, SourceInstanceID: "src", DBParameterGroupName: tc.group,
		})
		requireNoError(t, err)
		assertEqual(t, tc.want, rep.DBParameterGroupName)
	}
}

func TestListTagsForDefaultParameterGroups(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pg", Engine: "postgres", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "ap", Engine: "aurora-postgresql", EngineVersion: "15.4"})
	requireNoError(t, err)

	groups, err := m.DescribeDBParameterGroups(ctx, nil)
	requireNoError(t, err)

	clusterGroups, err := m.DescribeDBClusterParameterGroups(ctx, nil)
	requireNoError(t, err)

	if len(groups) != 1 || len(clusterGroups) != 1 {
		t.Fatalf("got %d groups and %d cluster groups, want 1 and 1", len(groups), len(clusterGroups))
	}

	for _, arn := range []string{
		groups[0].ARN, clusterGroups[0].ARN,
		parameterGroupARN("us-east-1", m.opts.AccountID, "default.mysql9.7"),
	} {
		tags, err := m.ListTagsForResource(ctx, arn)
		requireNoError(t, err)

		if len(tags) != 0 {
			t.Errorf("tags of %s = %v, want none", arn, tags)
		}
	}

	for _, arn := range []string{
		parameterGroupARN("us-east-1", m.opts.AccountID, "default.postgres99"),
		clusterParameterGroupARN("us-east-1", m.opts.AccountID, "default.bogus"),
	} {
		if _, err := m.ListTagsForResource(ctx, arn); !cerrors.IsNotFound(err) {
			t.Errorf("ListTagsForResource(%s): want NotFound, got %v", arn, err)
		}
	}
}

// ApplyImmediately also applies a pending upgrade, so a group named on that
// request must match the pending version's family.
func TestGroupFamilyFollowsPendingUpgrade(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pg", Engine: "postgres", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "ap", Engine: "aurora-postgresql", EngineVersion: "15.4"})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{EngineVersion: "16.2", AllowMajorVersionUpgrade: true})
	requireNoError(t, err)

	_, err = m.ModifyCluster(ctx, "ap", rdsdriver.ModifyInstanceInput{EngineVersion: "16.1", AllowMajorVersionUpgrade: true})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{
		DBParameterGroupName: "default.postgres15", ApplyImmediately: true,
	})
	requireCombination(t, err)

	inst, err := m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{
		DBParameterGroupName: "default.postgres16", ApplyImmediately: true,
	})
	requireNoError(t, err)
	assertEqual(t, "16.2", inst.EngineVersion)

	cl, err := m.ModifyCluster(ctx, "ap", rdsdriver.ModifyInstanceInput{
		DBClusterParameterGroupName: "default.aurora-postgresql16", ApplyImmediately: true,
	})
	requireNoError(t, err)
	assertEqual(t, "16.1", cl.EngineVersion)
}
