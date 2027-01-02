package cosmospostgresql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// A replica names the subscription of its primary, and only its own
// subscription promotes it.
func TestReplicaOfASecondSubscription(t *testing.T) {
	m := New(config.NewOptions(config.WithAzureSubscriptions("sub-a", "sub-b")))
	ctxA := scope.WithSubscription(context.Background(), "sub-a")
	ctxB := scope.WithSubscription(context.Background(), "sub-b")

	if _, _, err := m.CreateOrUpdateCluster(ctxB, cpgdriver.CreateClusterConfig{Name: "primary", ResourceGroup: "rg"}); err != nil {
		t.Fatal(err)
	}

	source := func(sub string) string {
		return "/subscriptions/" + sub + "/resourceGroups/rg/providers/Microsoft.DBforPostgreSQL/serverGroupsv2/primary"
	}
	replica := func(ctx context.Context, sub string) error {
		_, _, err := m.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{
			Name: "replica", ResourceGroup: "rg", SourceResourceID: source(sub), SourceLocation: "eastus",
		})

		return err
	}

	if err := replica(ctxB, "sub-a"); !cerrors.IsNotFound(err) {
		t.Errorf("replica of a primary that is in another subscription = %v, want NotFound", err)
	}

	primary, err := m.GetCluster(ctxB, "rg", "primary")
	if err != nil || len(primary.ReadReplicas) != 0 {
		t.Errorf("primary after the refusal: %v, %v", primary, err)
	}

	if err := replica(ctxA, "sub-b"); err != nil {
		t.Fatalf("replica of sub-a with the primary of sub-b: %v", err)
	}

	if err := m.PromoteReadReplica(ctxB, "rg", "replica"); !cerrors.IsNotFound(err) {
		t.Errorf("promote from another subscription = %v, want NotFound", err)
	}

	got, err := m.GetCluster(ctxA, "rg", "replica")
	if err != nil || got.SourceResourceID != source("sub-b") {
		t.Errorf("replica after the refused promote: %v, %v", got, err)
	}

	if err := m.PromoteReadReplica(ctxA, "rg", "replica"); err != nil {
		t.Errorf("promote in its own subscription: %v", err)
	}
}
