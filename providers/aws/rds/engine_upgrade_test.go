package rds

import (
	"context"
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestEngineMajorClassification(t *testing.T) {
	cases := []struct {
		engine, cur, next string
		major, downgrade  bool
	}{
		{"postgres", "15.4", "16.2", true, false},
		{"postgres", "15.3", "15.4", false, false},
		{"postgres", "16.2", "15.4", true, true},
		{"postgres", "9.5.1", "9.6.1", true, false},
		{"mysql", "5.7.44", "8.0.35", true, false},
		{"mysql", "8.0.35", "8.0.36", false, false},
		{"mysql", "8.0.36", "8.0.35", false, true},
		{"aurora-mysql", "8.0.mysql_aurora.3.04.0", "8.0.mysql_aurora.3.05.2", false, false},
		{"aurora-mysql", "5.7.mysql_aurora.2.11.2", "8.0.mysql_aurora.3.05.2", true, false},
		{"aurora-postgresql", "14.9", "15.4", true, false},
		{"sqlserver-se", "15.00.4073.23.v1", "16.00.4085.2.v1", true, false},
		{"oracle-ee", "19.0.0.0.ru-2023-01.rur-2023-01.r1", "21.0.0.0.ru-2023-01.rur-2023-01.r1", true, false},
		{"unknown-engine", "1.2.3", "1.2.4", false, false},
		{"postgres", "abc", "def", false, false},
	}

	for _, tc := range cases {
		if got := isMajorVersionUpgrade(tc.engine, tc.cur, tc.next); got != tc.major {
			t.Errorf("%s %s->%s major: got %v want %v", tc.engine, tc.cur, tc.next, got, tc.major)
		}

		if got := isVersionDowngrade(tc.cur, tc.next); got != tc.downgrade {
			t.Errorf("%s %s->%s downgrade: got %v want %v", tc.engine, tc.cur, tc.next, got, tc.downgrade)
		}
	}
}

func requireCombination(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, rdsdriver.ErrInvalidParameterCombination) {
		t.Fatalf("want InvalidParameterCombination, got %v", err)
	}
}

func TestModifyInstanceMajorUpgrade(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "admin",
	})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{EngineVersion: "16.2", ApplyImmediately: true})
	requireCombination(t, err)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{
		EngineVersion: "16.2", ApplyImmediately: true, AllowMajorVersionUpgrade: true,
	})
	requireNoError(t, err)

	got, _ := m.DescribeInstances(ctx, []string{"pg"})
	assertEqual(t, "16.2", got[0].EngineVersion)

	_, err = m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{EngineVersion: "15.4", ApplyImmediately: true})
	requireCombination(t, err)

	got, _ = m.DescribeInstances(ctx, []string{"pg"})
	assertEqual(t, "16.2", got[0].EngineVersion)
}

func TestModifyInstanceMinorUpgradeNeedsNoFlag(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "my", Engine: "mysql", EngineVersion: "8.0.35", MasterUsername: "a"})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "my", rdsdriver.ModifyInstanceInput{EngineVersion: "8.0.36", ApplyImmediately: true})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "my", rdsdriver.ModifyInstanceInput{EngineVersion: "8.0.35", ApplyImmediately: true})
	requireCombination(t, err)
}

func TestModifyInstanceMajorUpgradeCustomGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "old-pg", Family: "postgres15"})
	requireNoError(t, err)
	_, err = m.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "new-pg", Family: "postgres16"})
	requireNoError(t, err)
	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "a", DBParameterGroupName: "old-pg",
	})
	requireNoError(t, err)

	up := rdsdriver.ModifyInstanceInput{EngineVersion: "16.2", ApplyImmediately: true, AllowMajorVersionUpgrade: true}

	_, err = m.ModifyInstance(ctx, "pg", up)
	requireCombination(t, err)

	up.DBParameterGroupName = "old-pg"
	_, err = m.ModifyInstance(ctx, "pg", up)
	requireCombination(t, err)

	up.DBParameterGroupName = "new-pg"
	inst, err := m.ModifyInstance(ctx, "pg", up)
	requireNoError(t, err)
	assertEqual(t, "new-pg", inst.DBParameterGroupName)
}

func TestModifyInstanceMajorUpgradeSwitchesDefaultGroup(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pg", Engine: "postgres", EngineVersion: "15.4", MasterUsername: "a", DBParameterGroupName: "default.postgres15",
	})
	requireNoError(t, err)

	inst, err := m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{
		EngineVersion: "16.2", ApplyImmediately: true, AllowMajorVersionUpgrade: true,
	})
	requireNoError(t, err)
	assertEqual(t, "default.postgres16", inst.DBParameterGroupName)
}

func newAuroraPGCluster(t *testing.T, m *Mock, groupName string) {
	t.Helper()

	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "cl", Engine: "aurora-postgresql", EngineVersion: "15.4", MasterUsername: "a",
		DBClusterParameterGroupName: groupName,
	})
	requireNoError(t, err)

	for _, id := range []string{"cl-1", "cl-2"} {
		_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: id, Engine: "aurora-postgresql", EngineVersion: "15.4", ClusterID: "cl",
			DBParameterGroupName: "default.aurora-postgresql15",
		})
		requireNoError(t, err)
	}
}

func TestModifyClusterPropagatesVersionToMembers(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	newAuroraPGCluster(t, m, "")

	cl, err := m.ModifyCluster(ctx, "cl", rdsdriver.ModifyInstanceInput{
		EngineVersion: "16.1", AllowMajorVersionUpgrade: true, ApplyImmediately: true,
	})
	requireNoError(t, err)
	assertEqual(t, "16.1", cl.EngineVersion)

	members, err := m.DescribeInstances(ctx, []string{"cl-1", "cl-2"})
	requireNoError(t, err)

	for i := range members {
		assertEqual(t, "16.1", members[i].EngineVersion)
		assertEqual(t, "default.aurora-postgresql16", members[i].DBParameterGroupName)
	}
}

func TestModifyClusterRejectedLeavesStateUnchanged(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateDBClusterParameterGroup(ctx, rdsdriver.ParameterGroupConfig{Name: "old-cpg", Family: "aurora-postgresql15"})
	requireNoError(t, err)

	newAuroraPGCluster(t, m, "old-cpg")

	for _, in := range []rdsdriver.ModifyInstanceInput{
		{EngineVersion: "16.1"},                                 // major without flag
		{EngineVersion: "16.1", AllowMajorVersionUpgrade: true}, // custom old-family group
		{EngineVersion: "14.9"},                                 // downgrade
	} {
		_, err = m.ModifyCluster(ctx, "cl", in)
		requireCombination(t, err)
	}

	cls, _ := m.DescribeClusters(ctx, []string{"cl"})
	assertEqual(t, "15.4", cls[0].EngineVersion)

	members, _ := m.DescribeInstances(ctx, []string{"cl-1", "cl-2"})
	for i := range members {
		assertEqual(t, "15.4", members[i].EngineVersion)
	}
}

func TestModifyInstanceVersionOnClusterMemberRejected(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	newAuroraPGCluster(t, m, "")

	_, err := m.ModifyInstance(ctx, "cl-1", rdsdriver.ModifyInstanceInput{EngineVersion: "15.5", ApplyImmediately: true})
	requireCombination(t, err)

	// A same-version request (what Terraform sends after the cluster bump) is a no-op.
	_, err = m.ModifyInstance(ctx, "cl-1", rdsdriver.ModifyInstanceInput{EngineVersion: "15.4", ApplyImmediately: true})
	requireNoError(t, err)
}

func TestListTagsForEventSubscriptionARN(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	missing := eventSubscriptionARN("us-east-1", "123456789012", "ghost")

	_, err := m.ListTagsForResource(ctx, missing)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound, got %v", err)
	}

	if got := err.Error(); !containsStr(got, "event subscription") {
		t.Fatalf("error should name the event subscription, got %q", got)
	}

	sub, err := m.CreateEventSubscription(ctx, rdsdriver.EventSubscriptionConfig{
		Name: "es1", SnsTopicARN: "arn:aws:sns:us-east-1:123456789012:t", Enabled: true, Tags: map[string]string{"a": "b"},
	})
	requireNoError(t, err)

	tags, err := m.ListTagsForResource(ctx, sub.ARN)
	requireNoError(t, err)
	assertEqual(t, "b", tags["a"])

	requireNoError(t, m.AddTagsToResource(ctx, sub.ARN, map[string]string{"c": "d"}))
	tags, _ = m.ListTagsForResource(ctx, sub.ARN)
	assertEqual(t, 2, len(tags))

	_, err = m.DeleteEventSubscription(ctx, "es1")
	requireNoError(t, err)

	_, err = m.ListTagsForResource(ctx, sub.ARN)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("deleted subscription: want NotFound, got %v", err)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}

	return false
}
