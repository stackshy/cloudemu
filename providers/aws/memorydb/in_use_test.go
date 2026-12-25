package memorydb

import (
	"context"
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

func TestDeleteUserLeavesItsACLs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, u := range []string{"u1", "u2"} {
		_, err := m.CreateUser(ctx, mdbdriver.CreateUserConfig{Name: u, AccessString: "on ~* +@all"})
		requireNoError(t, err)
	}

	for _, a := range []string{"a1", "a2"} {
		_, err := m.CreateACL(ctx, a, []string{"u1", "u2"}, nil)
		requireNoError(t, err)
	}

	_, err := m.DeleteUser(ctx, "u1")
	requireNoError(t, err)

	acls, err := m.DescribeACLs(ctx, []string{"a1", "a2"})
	requireNoError(t, err)

	for _, a := range acls {
		if len(a.UserNames) != 1 || a.UserNames[0] != "u2" {
			t.Errorf("%s users = %v, want [u2]", a.Name, a.UserNames)
		}
	}
}

// A refused UpdateCluster must not move the cluster to the other ACL.
func TestUpdateClusterRefusedKeepsACL(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, a := range []string{"old", "new"} {
		_, err := m.CreateACL(ctx, a, nil, nil)
		requireNoError(t, err)
	}

	_, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", ACLName: "old"})
	requireNoError(t, err)

	tooMany := 1000

	for name, cfg := range map[string]mdbdriver.UpdateClusterConfig{
		"unknown parameter group": {Name: "c1", ACLName: "new", ParameterGroupName: "ghost"},
		"too many shards":         {Name: "c1", ACLName: "new", ShardCount: &tooMany},
	} {
		if _, err := m.UpdateCluster(ctx, cfg); err == nil {
			t.Fatalf("%s: accepted", name)
		}

		var api *mdbdriver.APIError
		if _, err := m.DeleteACL(ctx, "old"); !errors.As(err, &api) || !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("%s: delete the ACL in use: got %v", name, err)
		}
	}

	if _, err := m.DeleteACL(ctx, "new"); err != nil {
		t.Fatalf("delete the unused ACL: %v", err)
	}
}

func TestUnknownUserIsNotFound(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateACL(ctx, "a1", []string{"ghost"}, nil); !cerrors.IsNotFound(err) {
		t.Errorf("CreateACL: got %v, want NotFound", err)
	}

	if _, err := m.UpdateACL(ctx, "open-access", []string{"ghost"}, nil); !cerrors.IsNotFound(err) {
		t.Errorf("UpdateACL: got %v, want NotFound", err)
	}
}
