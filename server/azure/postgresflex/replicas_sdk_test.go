package postgresflex_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	pgv4 "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers/v4"
)

// The az CLI reads the replication role and the network block of every server.
func TestSDKServerReplicationAndNetwork(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	servers := cf.NewServersClient()

	putServer(t, cf, "rg-team-a", "main")

	check := func(name, role string, capacity int32, access string) {
		t.Helper()

		got, err := servers.Get(ctx, "rg-team-a", name, nil)
		if err != nil {
			t.Fatal(err)
		}

		p := got.Properties
		if p.ReplicationRole == nil || string(*p.ReplicationRole) != role || p.ReplicaCapacity == nil || *p.ReplicaCapacity != capacity {
			t.Errorf("%s: role = %v, capacity = %v, want %s, %d", name, p.ReplicationRole, p.ReplicaCapacity, role, capacity)
		}

		if p.Network == nil || p.Network.PublicNetworkAccess == nil || string(*p.Network.PublicNetworkAccess) != access {
			t.Errorf("%s: network = %+v, want %s", name, p.Network, access)
		}
	}

	check("main", "Primary", 5, "Enabled")

	main, err := servers.Get(ctx, "rg-team-a", "main", nil)
	if err != nil {
		t.Fatal(err)
	}

	p, err := servers.BeginCreate(ctx, "rg-team-a", "copy", pgv4.Server{
		Location: to.Ptr("eastus"),
		Properties: &pgv4.ServerProperties{
			CreateMode: to.Ptr(pgv4.CreateModeReplica), SourceServerResourceID: main.ID,
			Network: &pgv4.Network{DelegatedSubnetResourceID: to.Ptr("/subscriptions/s/subnets/x")},
		},
	}, nil)
	done(t, p, err)
	check("copy", "AsyncReplica", 0, "Disabled")

	promote := pgv4.ServerForUpdate{Properties: &pgv4.ServerPropertiesForUpdate{
		ReplicationRole: to.Ptr(pgv4.ReplicationRoleNone),
		Network:         &pgv4.Network{PublicNetworkAccess: to.Ptr(pgv4.ServerPublicNetworkAccessStateEnabled)},
	}}

	u, err := servers.BeginUpdate(ctx, "rg-team-a", "copy", promote, nil)
	done(t, u, err)
	check("copy", "Primary", 5, "Enabled")

	_, err = servers.BeginUpdate(ctx, "rg-team-a", "copy", promote, nil)
	wantARMError(t, "promote a primary", err, http.StatusBadRequest, "InvalidParameter")
}
