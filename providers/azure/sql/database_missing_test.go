package sql

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestListDatabasesOfMissingServer(t *testing.T) {
	m := newTestMock()

	_, err := m.ListDatabases(context.Background(), "no-such-server")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("list databases of a missing server: got %v, want NotFound", err)
	}
}

func TestUpdateMissingDatabaseCreatesNothing(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv"}); err != nil {
		t.Fatalf("create server: %v", err)
	}

	_, err := m.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "ghost"})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("update a missing database: got %v, want NotFound", err)
	}

	_, err = m.GetDatabase(ctx, "srv", "ghost")
	if !cerrors.IsNotFound(err) {
		t.Fatalf("the failed update left a database behind: %v", err)
	}
}
