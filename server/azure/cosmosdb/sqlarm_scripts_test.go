package cosmosdb_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestSDKSQLScriptsControlPlane(t *testing.T) {
	ctx := context.Background()
	env := newSQLEnv(t)
	env.createAccount(t, "rg-1", "acct-scripts", "eastus")
	env.putDatabase(t, "rg-1", "acct-scripts", "db1", nil)
	env.putContainer(t, "rg-1", "acct-scripts", "db1", &armcosmos.SQLContainerResource{
		ID:           to.Ptr("c1"),
		PartitionKey: &armcosmos.ContainerPartitionKey{Paths: []*string{to.Ptr("/pk")}},
	}, nil)

	sp, err := env.sql.BeginCreateUpdateSQLStoredProcedure(ctx, "rg-1", "acct-scripts", "db1", "c1", "sp1",
		armcosmos.SQLStoredProcedureCreateUpdateParameters{Properties: &armcosmos.SQLStoredProcedureCreateUpdateProperties{
			Resource: &armcosmos.SQLStoredProcedureResource{ID: to.Ptr("sp1"), Body: to.Ptr("function () {}")},
		}}, nil)
	require.NoError(t, err)
	spRes, err := sp.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, "function () {}", *spRes.Properties.Resource.Body)
	assert.Contains(t, *spRes.ID, "/containers/c1/storedProcedures/sp1")

	tr, err := env.sql.BeginCreateUpdateSQLTrigger(ctx, "rg-1", "acct-scripts", "db1", "c1", "t1",
		armcosmos.SQLTriggerCreateUpdateParameters{Properties: &armcosmos.SQLTriggerCreateUpdateProperties{
			Resource: &armcosmos.SQLTriggerResource{
				ID: to.Ptr("t1"), Body: to.Ptr("function () {}"),
				TriggerType: to.Ptr(armcosmos.TriggerTypePost), TriggerOperation: to.Ptr(armcosmos.TriggerOperationDelete),
			},
		}}, nil)
	require.NoError(t, err)
	_, err = tr.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	got, err := env.sql.GetSQLTrigger(ctx, "rg-1", "acct-scripts", "db1", "c1", "t1", nil)
	require.NoError(t, err)
	assert.Equal(t, armcosmos.TriggerTypePost, *got.Properties.Resource.TriggerType)

	udf, err := env.sql.BeginCreateUpdateSQLUserDefinedFunction(ctx, "rg-1", "acct-scripts", "db1", "c1", "f1",
		armcosmos.SQLUserDefinedFunctionCreateUpdateParameters{Properties: &armcosmos.SQLUserDefinedFunctionCreateUpdateProperties{
			Resource: &armcosmos.SQLUserDefinedFunctionResource{ID: to.Ptr("f1"), Body: to.Ptr("function (x) { return x; }")},
		}}, nil)
	require.NoError(t, err)
	_, err = udf.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	pager := env.sql.NewListSQLStoredProceduresPager("rg-1", "acct-scripts", "db1", "c1", nil)
	page, err := pager.NextPage(ctx)
	require.NoError(t, err)
	assert.Len(t, page.Value, 1)

	_, err = env.sql.BeginCreateUpdateSQLTrigger(ctx, "rg-1", "acct-scripts", "db1", "c1", "bad",
		armcosmos.SQLTriggerCreateUpdateParameters{Properties: &armcosmos.SQLTriggerCreateUpdateProperties{
			Resource: &armcosmos.SQLTriggerResource{ID: to.Ptr("bad"), Body: to.Ptr("x")},
		}}, nil)
	wantRespErr(t, err, 400, "trigger without type and operation")

	_, err = env.sql.BeginCreateUpdateSQLStoredProcedure(ctx, "rg-1", "acct-scripts", "db1", "missing", "sp1",
		armcosmos.SQLStoredProcedureCreateUpdateParameters{Properties: &armcosmos.SQLStoredProcedureCreateUpdateProperties{
			Resource: &armcosmos.SQLStoredProcedureResource{ID: to.Ptr("sp1"), Body: to.Ptr("x")},
		}}, nil)
	wantRespErr(t, err, 404, "stored procedure on a missing container")

	del, err := env.sql.BeginDeleteSQLStoredProcedure(ctx, "rg-1", "acct-scripts", "db1", "c1", "sp1", nil)
	require.NoError(t, err)
	_, err = del.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	_, err = env.sql.GetSQLStoredProcedure(ctx, "rg-1", "acct-scripts", "db1", "c1", "sp1", nil)
	wantRespErr(t, err, 404, "get a deleted stored procedure")
}

// TestSDKSQLStateSurvivesSnapshot checks that ARM-created databases, their
// throughput and container settings come back after a provider snapshot and
// restore into a fresh server.
func TestSDKSQLStateSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure()
	env := newSQLEnvWith(t, src.CosmosDB)
	env.createAccount(t, "rg-1", "acct-snap", "eastus")
	env.putDatabase(t, "rg-1", "acct-snap", "db1", &armcosmos.CreateUpdateOptions{Throughput: to.Ptr[int32](600)})
	env.putContainer(t, "rg-1", "acct-snap", "db1", &armcosmos.SQLContainerResource{
		ID:              to.Ptr("c1"),
		PartitionKey:    &armcosmos.ContainerPartitionKey{Paths: []*string{to.Ptr("/pk")}},
		DefaultTTL:      to.Ptr[int32](120),
		IndexingPolicy:  &armcosmos.IndexingPolicy{IndexingMode: to.Ptr(armcosmos.IndexingModeConsistent)},
		UniqueKeyPolicy: &armcosmos.UniqueKeyPolicy{UniqueKeys: []*armcosmos.UniqueKey{{Paths: []*string{to.Ptr("/email")}}}},
	}, &armcosmos.CreateUpdateOptions{AutoscaleSettings: &armcosmos.AutoscaleSettings{MaxThroughput: to.Ptr[int32](4000)}})

	data, err := snapshottest.Take(ctx, src.CosmosDB, snapshot.Options{})
	require.NoError(t, err)

	dst := cloudemu.NewAzure()
	require.NoError(t, dst.CosmosDB.Restore(ctx, data))

	restored := newSQLEnvWith(t, dst.CosmosDB)
	ensureRG(t, restored.ts, "sub-1", "rg-1")

	_, err = restored.sql.GetSQLDatabase(ctx, "rg-1", "acct-snap", "db1", nil)
	require.NoError(t, err)

	dbTP, err := restored.sql.GetSQLDatabaseThroughput(ctx, "rg-1", "acct-snap", "db1", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(600), *dbTP.Properties.Resource.Throughput)

	c, err := restored.sql.GetSQLContainer(ctx, "rg-1", "acct-snap", "db1", "c1", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(120), *c.Properties.Resource.DefaultTTL)
	assert.Equal(t, armcosmos.IndexingModeConsistent, *c.Properties.Resource.IndexingPolicy.IndexingMode)
	require.Len(t, c.Properties.Resource.UniqueKeyPolicy.UniqueKeys, 1)

	cTP, err := restored.sql.GetSQLContainerThroughput(ctx, "rg-1", "acct-snap", "db1", "c1", nil)
	require.NoError(t, err)
	assert.Equal(t, int32(4000), *cTP.Properties.Resource.AutoscaleSettings.MaxThroughput)
}
