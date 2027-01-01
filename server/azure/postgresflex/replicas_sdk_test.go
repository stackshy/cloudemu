package postgresflex_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	pgv4 "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers/v4"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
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

	copied, err := servers.Get(ctx, "rg-team-a", "copy", nil)
	if err != nil || copied.Properties.SourceServerResourceID == nil || *copied.Properties.SourceServerResourceID != *main.ID {
		t.Errorf("source of the replica = %+v, %v", copied.Properties, err)
	}

	u, err := servers.BeginUpdate(ctx, "rg-team-a", "copy", promote, nil)
	done(t, u, err)
	check("copy", "Primary", 5, "Enabled")

	alone, err := servers.Get(ctx, "rg-team-a", "copy", nil)
	if err != nil || alone.Properties.SourceServerResourceID != nil || alone.Properties.CreateMode != nil {
		t.Errorf("after promotion: %+v, %v", alone.Properties, err)
	}

	_, err = servers.BeginUpdate(ctx, "rg-team-a", "copy", promote, nil)
	wantARMError(t, "promote a primary", err, http.StatusBadRequest, "InvalidParameter")
}

func putReplica(t *testing.T, cf *pgv4.ClientFactory, rg, name, sourceRG, source string) {
	t.Helper()

	p, err := cf.NewServersClient().BeginCreate(context.Background(), rg, name, replicaOf(serverID(subID, sourceRG, source)), nil)
	done(t, p, err)
}

func replicaOf(id string) pgv4.Server {
	return pgv4.Server{Location: to.Ptr("eastus"), Properties: &pgv4.ServerProperties{
		CreateMode: to.Ptr(pgv4.CreateModeReplica), SourceServerResourceID: to.Ptr(id),
	}}
}

func serverID(sub, rg, name string) string {
	return "/subscriptions/" + sub + "/resourceGroups/" + rg + "/providers/Microsoft.DBforPostgreSQL/flexibleServers/" + name
}

func TestSDKReplicaSource(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	servers := cf.NewServersClient()
	sqlServer := "/subscriptions/" + subID + "/resourceGroups/rg-team-a/providers/Microsoft.Sql/servers/main"

	putServer(t, cf, "rg-team-a", "main")

	// A replica can be in another resource group than its source.
	putReplica(t, cf, "rg-team-b", "copy", "rg-team-a", "main")

	for name, tc := range map[string]struct {
		id     string
		status int
		code   string
	}{
		"no source":            {"", http.StatusBadRequest, "InvalidParameterValue"},
		"bare name":            {"main", http.StatusBadRequest, "InvalidParameterValue"},
		"other type":           {sqlServer, http.StatusBadRequest, "InvalidParameterValue"},
		"missing server":       {serverID(subID, "rg-team-a", "none"), http.StatusNotFound, "ResourceNotFound"},
		"wrong group":          {serverID(subID, "rg-team-b", "main"), http.StatusNotFound, "ResourceNotFound"},
		"another subscription": {serverID("other", "rg-team-a", "main"), http.StatusNotFound, "ResourceNotFound"},
	} {
		_, err := servers.BeginCreate(ctx, "rg-team-a", "bad", replicaOf(tc.id), nil)
		wantARMError(t, name, err, tc.status, tc.code)
	}

	_, err := servers.Get(ctx, "rg-team-a", "bad", nil)
	wantARMError(t, "refused replica", err, http.StatusNotFound, "ResourceNotFound")

	password := pgv4.ServerForUpdate{Properties: &pgv4.ServerPropertiesForUpdate{AdministratorLoginPassword: to.Ptr("N3wPassw0rd!")}}
	_, err = servers.BeginUpdate(ctx, "rg-team-b", "copy", password, nil)
	wantARMError(t, "password of a replica", err, http.StatusBadRequest, "InvalidParameterValue")

	password.Properties.ReplicationRole = to.Ptr(pgv4.ReplicationRoleNone)
	_, err = servers.BeginUpdate(ctx, "rg-team-b", "copy", password, nil)
	wantARMError(t, "password with promotion", err, http.StatusBadRequest, "InvalidParameterValue")

	got, err := servers.Get(ctx, "rg-team-b", "copy", nil)
	if err != nil || *got.Properties.ReplicationRole != pgv4.ReplicationRoleAsyncReplica {
		t.Errorf("the refused request promoted the replica: %v", err)
	}

	_, err = servers.BeginDelete(ctx, "rg-team-a", "main", nil)
	wantARMError(t, "delete a primary with a replica", err, http.StatusConflict, "Conflict")
}

// Resource group names ignore case in every request.
func TestSDKResourceGroupIgnoresCase(t *testing.T) {
	ctx := context.Background()
	cf := newV4Factory(t)
	servers := cf.NewServersClient()

	putServer(t, cf, "rg-team-a", "main")
	putServer(t, cf, "RG-TEAM-A", "main")

	if _, err := servers.Get(ctx, "RG-Team-A", "main", nil); err != nil {
		t.Errorf("get: %v", err)
	}

	page, err := servers.NewListByResourceGroupPager("RG-TEAM-A", nil).NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Errorf("list = %d servers, %v", len(page.Value), err)
	}

	p, err := servers.BeginDelete(ctx, "RG-TEAM-A", "main", nil)
	done(t, p, err)

	_, err = servers.Get(ctx, "rg-team-a", "main", nil)
	wantARMError(t, "get after delete", err, http.StatusNotFound, "ResourceNotFound")
}

// A server without a recorded network setting, as in an older snapshot, reports
// the default: the az CLI fails without the block.
func TestSDKNetworkDefault(t *testing.T) {
	ctx := context.Background()
	provider := cloudemu.NewAzure().PostgresFlex

	if _, err := provider.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "main"}); err != nil {
		t.Fatal(err)
	}

	snap, err := provider.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "main"})
	if err != nil {
		t.Fatal(err)
	}

	restored, err := provider.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "old", SnapshotID: snap.ID})
	if err != nil || restored.PublicNetworkAccess != "Enabled" {
		t.Fatalf("restored = %+v, %v, want public access", restored, err)
	}

	client, err := pgv4.NewServersClient(subID, sdkconfig.AzureCredential(), clientOptsFor(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.Get(ctx, "rg-team-a", "old", nil)
	if err != nil || got.Properties.Network == nil || *got.Properties.Network.PublicNetworkAccess != "Enabled" {
		t.Errorf("network = %+v, %v", got.Properties, err)
	}
}
