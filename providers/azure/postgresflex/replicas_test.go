package postgresflex

import (
	"context"
	"fmt"
	"slices"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestReadReplicaRole(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	main, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "main", EngineVersion: "15", InstanceClass: "Standard_E4ds_v5", SKUTier: "MemoryOptimized",
		AllocatedStorage: 512, MasterUsername: "adm", Location: "eastus",
	})
	requireNoError(t, err)
	assertEqual(t, "Primary", main.ReplicationRole)
	assertEqual(t, "Enabled", main.PublicNetworkAccess)

	near, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "near", Location: "eastus", ReadReplicaSource: "main"})
	requireNoError(t, err)
	assertEqual(t, "AsyncReplica", near.ReplicationRole)
	assertEqual(t, "15 Standard_E4ds_v5 MemoryOptimized adm", near.EngineVersion+" "+near.InstanceClass+" "+near.SKUTier+" "+near.MasterUsername)
	assertEqual(t, 512, near.AllocatedStorage)

	far, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "far", Location: "westus", ReadReplicaSource: "main"})
	requireNoError(t, err)
	assertEqual(t, "GeoAsyncReplica", far.ReplicationRole)

	requireNoError(t, m.PromoteReplica(ctx, "near"))

	got, err := m.DescribeInstances(ctx, []string{"near"})
	requireNoError(t, err)
	assertEqual(t, "Primary", got[0].ReplicationRole)
	assertEqual(t, "", got[0].ReadReplicaSource)

	if err := m.PromoteReplica(ctx, "main"); !cerrors.IsInvalidArgument(err) {
		t.Errorf("promote a primary: %v", err)
	}

	if err := m.PromoteReplica(ctx, "none"); !cerrors.IsNotFound(err) {
		t.Errorf("promote a missing server: %v", err)
	}
}

func TestReadReplicaRules(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "main", "old")
	group := scope.Scope{Subscription: "s", ResourceGroup: "rg"}

	for id, cfg := range map[string]rdsdriver.InstanceConfig{
		"scoped":    {SKUTier: "GeneralPurpose", Scope: group},
		"burstable": {SKUTier: "Burstable"},
		"v13":       {SKUTier: "GeneralPurpose", EngineVersion: "13"},
	} {
		cfg.ID = id
		_, err := m.CreateInstance(ctx, cfg)
		requireNoError(t, err)
	}

	addReplicas(t, m, "main", "rep1", "rep2", "rep3", "rep4", "rep5")
	addReplicas(t, m, "rep1", "rep1-1")
	addReplicas(t, m, "v13", "v13-1")

	otherGroup := scope.Scope{Subscription: "s", ResourceGroup: "x"}
	otherSub := scope.Scope{Subscription: "x", ResourceGroup: "rg"}

	for name, tc := range map[string]struct {
		cfg  rdsdriver.InstanceConfig
		want func(error) bool
	}{
		"missing source": {rdsdriver.InstanceConfig{ReadReplicaSource: "none"}, cerrors.IsNotFound},
		"other group": {
			rdsdriver.InstanceConfig{ReadReplicaSource: "scoped", ReadReplicaSourceScope: otherGroup}, cerrors.IsNotFound,
		},
		"other sub": {
			rdsdriver.InstanceConfig{ReadReplicaSource: "scoped", ReadReplicaSourceScope: otherSub}, cerrors.IsNotFound,
		},
		"sixth replica":  {rdsdriver.InstanceConfig{ReadReplicaSource: "main"}, cerrors.IsInvalidArgument},
		"third level":    {rdsdriver.InstanceConfig{ReadReplicaSource: "rep1-1"}, cerrors.IsInvalidArgument},
		"cascade on 13":  {rdsdriver.InstanceConfig{ReadReplicaSource: "v13-1"}, cerrors.IsInvalidArgument},
		"burstable":      {rdsdriver.InstanceConfig{ReadReplicaSource: "burstable"}, cerrors.IsInvalidArgument},
		"burstable copy": {rdsdriver.InstanceConfig{ReadReplicaSource: "old", SKUTier: "Burstable"}, cerrors.IsInvalidArgument},
	} {
		tc.cfg.ID = "new"

		if _, err := m.CreateInstance(ctx, tc.cfg); !tc.want(err) {
			t.Errorf("%s: %v", name, err)
		}

		if _, err := m.DescribeInstances(ctx, []string{"new"}); !cerrors.IsNotFound(err) {
			t.Errorf("%s: the refused server exists", name)
		}
	}

	// The group in the id ignores case.
	group.ResourceGroup = "RG"
	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "new", ReadReplicaSource: "scoped", ReadReplicaSourceScope: group})
	requireNoError(t, err)
}

func TestReplicaPasswordRefused(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "main")
	addReplicas(t, m, "main", "copy")

	for name, input := range map[string]rdsdriver.ModifyInstanceInput{
		"password":               {MasterUserPassword: "N3w"},
		"password and promotion": {MasterUserPassword: "N3w", PromoteReplica: true},
	} {
		if _, err := m.ModifyInstance(ctx, "copy", input); armCode(err) != "InvalidParameterValue" {
			t.Errorf("%s: %v", name, err)
		}
	}

	got, err := m.DescribeInstances(ctx, []string{"copy"})
	requireNoError(t, err)
	assertEqual(t, "main", got[0].ReadReplicaSource)

	requireNoError(t, m.PromoteReplica(ctx, "copy"))

	_, err = m.ModifyInstance(ctx, "copy", rdsdriver.ModifyInstanceInput{MasterUserPassword: "N3w"})
	requireNoError(t, err)
}

func TestDeletePrimaryWithReplicas(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	create := func(id, group, source string) {
		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: id, SKUTier: "GeneralPurpose", ReadReplicaSource: source, Scope: scope.Scope{Subscription: "s", ResourceGroup: group},
		})
		requireNoError(t, err)
	}

	create("a-main", "rg1", "")
	create("b-copy", "rg1", "a-main")
	create("c-copy", "rg1", "b-copy")
	create("far", "rg2", "a-main")

	if err := m.DeleteInstance(ctx, "a-main"); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("delete a primary with replicas: %v", err)
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "s", ResourceGroup: "rg1"}); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("purge with a replica in another group: %v", err)
	}

	left := m.instances.Keys()
	slices.Sort(left)
	assertEqual(t, "[a-main far]", fmt.Sprint(left))

	requireNoError(t, m.DeleteInstance(ctx, "far"))
	requireNoError(t, m.Purge(ctx, scope.Scope{Subscription: "s", ResourceGroup: "rg1"}))
	assertEqual(t, 0, m.instances.Len())
}

func TestReplicaInheritsParameters(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "main")

	set := func(server, value string) {
		t.Helper()

		_, err := m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: server, Name: "max_connections", Value: value})
		requireNoError(t, err)
	}
	check := func(server, value string) {
		t.Helper()

		got, err := m.GetConfiguration(ctx, server, "max_connections")
		requireNoError(t, err)
		assertEqual(t, value, got.Value)
	}

	set("main", "300")
	addReplicas(t, m, "main", "copy")
	check("copy", "300")

	set("main", "400")
	check("copy", "300")

	set("copy", "500")
	check("main", "400")
}

// Server names are DNS names, so "Srv" cannot exist next to "srv".
func TestCreateRefusesInvalidName(t *testing.T) {
	m := newTestMock()

	for _, name := range []string{"Srv", "ab", "srv-", "s_v"} {
		if _, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{ID: name}); armCode(err) != "InvalidParameterValue" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
