package cosmosdb_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

const (
	tsGroup   = "rg-ts"
	tsAccount = "acct-ts"
	tsDB      = "db1"
	tsChild   = "c1"
)

// tsStart is when the timestamp tests create their resources.
func tsStart() time.Time { return time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC) }

// wantTS checks one _ts. armcosmos decodes it as a float32, so every value is
// compared as one, and the tests move the clock by whole hours.
func wantTS(t *testing.T, name string, got *float32, want time.Time) {
	t.Helper()

	require.NotNil(t, got, "%s has no _ts", name)
	assert.Equal(t, time.Unix(int64(float32(want.Unix())), 0).UTC(), time.Unix(int64(*got), 0).UTC(), "%s _ts", name)
}

func sqlTestContainer(ttl int32) *armcosmos.SQLContainerResource {
	return &armcosmos.SQLContainerResource{
		ID:           to.Ptr(tsChild),
		PartitionKey: &armcosmos.ContainerPartitionKey{Paths: []*string{to.Ptr("/pk")}, Kind: to.Ptr(armcosmos.PartitionKindHash)},
		DefaultTTL:   to.Ptr(ttl),
	}
}

func manualRU(ru int32) *armcosmos.CreateUpdateOptions {
	return &armcosmos.CreateUpdateOptions{Throughput: to.Ptr(ru)}
}

// requireARMTimes reads the test database, container and container throughput
// through armcosmos, by GET and by list.
func requireARMTimes(t *testing.T, env sqlEnv, db, container, offer time.Time) {
	t.Helper()

	ctx := context.Background()

	gotDB, err := env.sql.GetSQLDatabase(ctx, tsGroup, tsAccount, tsDB, nil)
	require.NoError(t, err)
	wantTS(t, "ARM database", gotDB.Properties.Resource.Ts, db)

	dbs, err := env.sql.NewListSQLDatabasesPager(tsGroup, tsAccount, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, dbs.Value, 1)
	wantTS(t, "ARM listed database", dbs.Value[0].Properties.Resource.Ts, db)

	gotC, err := env.sql.GetSQLContainer(ctx, tsGroup, tsAccount, tsDB, tsChild, nil)
	require.NoError(t, err)
	wantTS(t, "ARM container", gotC.Properties.Resource.Ts, container)

	cs, err := env.sql.NewListSQLContainersPager(tsGroup, tsAccount, tsDB, nil).NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, cs.Value, 1)
	wantTS(t, "ARM listed container", cs.Value[0].Properties.Resource.Ts, container)

	tp, err := env.sql.GetSQLContainerThroughput(ctx, tsGroup, tsAccount, tsDB, tsChild, nil)
	require.NoError(t, err)
	wantTS(t, "ARM container throughput", tp.Properties.Resource.Ts, offer)
}

// requireDataPlaneTimes reads the same three resources through azcosmos.
func requireDataPlaneTimes(t *testing.T, env sqlEnv, db, container, offer time.Time) {
	t.Helper()

	ctx := context.Background()
	client := newDataPlaneClient(t, env, tsAccount)

	dbc, err := client.NewDatabase(tsDB)
	require.NoError(t, err)

	gotDB, err := dbc.Read(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, db, gotDB.DatabaseProperties.LastModified.UTC(), "azcosmos database _ts")

	cc, err := dbc.NewContainer(tsChild)
	require.NoError(t, err)

	gotC, err := cc.Read(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, container, gotC.ContainerProperties.LastModified.UTC(), "azcosmos container _ts")

	tp, err := cc.ReadThroughput(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, offer, tp.ThroughputProperties.LastModified.UTC(), "azcosmos container throughput _ts")
}

// TestSDKSQLResourceTimestamps checks the _ts of a database, a container and
// its throughput: it is the time of the last create or replace, a later read
// does not move it, ARM and the data plane agree, and it survives a snapshot.
func TestSDKSQLResourceTimestamps(t *testing.T) {
	clock := config.NewFakeClock(tsStart())
	src := cloudemu.NewAzure(config.WithClock(clock))
	env := newSQLEnvWith(t, src.CosmosDB)

	env.createAccount(t, tsGroup, tsAccount, "eastus")
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	env.putContainer(t, tsGroup, tsAccount, tsDB, sqlTestContainer(60), manualRU(400))

	db, container, offer := tsStart(), tsStart(), tsStart()

	check := func(t *testing.T, env sqlEnv) {
		t.Helper()
		requireARMTimes(t, env, db, container, offer)
		requireDataPlaneTimes(t, env, db, container, offer)
	}

	clock.Advance(time.Hour)
	check(t, env)

	container = clock.Now()
	replaced := env.putContainer(t, tsGroup, tsAccount, tsDB, sqlTestContainer(120), nil)
	wantTS(t, "container PUT response", replaced.Properties.Resource.Ts, container)

	clock.Advance(time.Hour)
	check(t, env)

	db = clock.Now()
	putDB := env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	wantTS(t, "database PUT response", putDB.Properties.Resource.Ts, db)

	clock.Advance(time.Hour)
	check(t, env)

	offer = clock.Now()
	updateContainerThroughput(t, env, tsGroup, tsAccount, tsDB, tsChild, &armcosmos.ThroughputSettingsResource{Throughput: to.Ptr[int32](800)})

	clock.Advance(time.Hour)
	check(t, env)

	data, err := snapshottest.Take(context.Background(), src.CosmosDB, snapshot.Options{})
	require.NoError(t, err)

	clock.Advance(time.Hour)

	dst := cloudemu.NewAzure(config.WithClock(clock))
	require.NoError(t, dst.CosmosDB.Restore(context.Background(), data))

	restored := newSQLEnvWith(t, dst.CosmosDB)
	ensureRG(t, restored.ts, "sub-1", tsGroup)
	check(t, restored)
}

// TestSDKDataPlaneResourceTimestamps checks the _ts of a database, a container
// and an offer that azcosmos created: the create and replace responses carry
// the write time, and a rejected create does not move it.
func TestSDKDataPlaneResourceTimestamps(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(tsStart())
	env := newSQLEnvWith(t, cloudemu.NewAzure(config.WithClock(clock)).CosmosDB)
	env.createAccount(t, tsGroup, tsAccount, "eastus")

	client := newDataPlaneClient(t, env, tsAccount)
	manual := azcosmos.NewManualThroughputProperties(400)
	props := azcosmos.ContainerProperties{ID: tsChild, PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}}}

	created, err := client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: tsDB}, nil)
	require.NoError(t, err)
	assert.Equal(t, tsStart(), created.DatabaseProperties.LastModified.UTC(), "database create response")

	dbc, err := client.NewDatabase(tsDB)
	require.NoError(t, err)

	createdC, err := dbc.CreateContainer(ctx, props, &azcosmos.CreateContainerOptions{ThroughputProperties: &manual})
	require.NoError(t, err)
	assert.Equal(t, tsStart(), createdC.ContainerProperties.LastModified.UTC(), "container create response")

	clock.Advance(time.Hour)

	_, err = client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: tsDB}, nil)
	wantRespErr(t, err, 409, "create an existing database")
	_, err = dbc.CreateContainer(ctx, props, nil)
	wantRespErr(t, err, 409, "create an existing container")

	requireDataPlaneTimes(t, env, tsStart(), tsStart(), tsStart())
	requireARMTimes(t, env, tsStart(), tsStart(), tsStart())

	cc, err := dbc.NewContainer(tsChild)
	require.NoError(t, err)

	replaced, err := cc.ReplaceThroughput(ctx, azcosmos.NewManualThroughputProperties(1000), nil)
	require.NoError(t, err)
	assert.Equal(t, clock.Now(), replaced.ThroughputProperties.LastModified.UTC(), "throughput replace response")
}

// TestSDKMongoResourceTimestamps is TestSDKSQLResourceTimestamps for a Mongo
// database, collection and collection throughput.
func TestSDKMongoResourceTimestamps(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(tsStart())
	src := cloudemu.NewAzure(config.WithClock(clock))
	env := newMongoEnvWith(t, src.CosmosDB)

	shard := &armcosmos.MongoDBCollectionResource{ID: to.Ptr(tsChild), ShardKey: map[string]*string{"k": to.Ptr("Hash")}}

	env.createAccount(t, tsGroup, tsAccount, "eastus")
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	env.putCollection(t, tsGroup, tsAccount, tsDB, shard, manualRU(400))

	db, coll, offer := tsStart(), tsStart(), tsStart()

	check := func(t *testing.T, env mongoEnv) {
		t.Helper()

		gotDB, err := env.mongo.GetMongoDBDatabase(ctx, tsGroup, tsAccount, tsDB, nil)
		require.NoError(t, err)
		wantTS(t, "Mongo database", gotDB.Properties.Resource.Ts, db)

		gotC, err := env.mongo.GetMongoDBCollection(ctx, tsGroup, tsAccount, tsDB, tsChild, nil)
		require.NoError(t, err)
		wantTS(t, "Mongo collection", gotC.Properties.Resource.Ts, coll)

		tp, err := env.mongo.GetMongoDBCollectionThroughput(ctx, tsGroup, tsAccount, tsDB, tsChild, nil)
		require.NoError(t, err)
		wantTS(t, "Mongo collection throughput", tp.Properties.Resource.Ts, offer)
	}

	clock.Advance(time.Hour)
	check(t, env)

	coll = clock.Now()
	env.putCollection(t, tsGroup, tsAccount, tsDB, shard, nil)
	clock.Advance(time.Hour)
	check(t, env)

	db = clock.Now()
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	clock.Advance(time.Hour)
	check(t, env)

	offer = clock.Now()
	updateMongoCollectionThroughput(t, env, tsGroup, tsAccount, tsDB, tsChild,
		&armcosmos.ThroughputSettingsResource{Throughput: to.Ptr[int32](800)})
	clock.Advance(time.Hour)
	check(t, env)

	data, err := snapshottest.Take(ctx, src.CosmosDB, snapshot.Options{})
	require.NoError(t, err)

	clock.Advance(time.Hour)

	dst := cloudemu.NewAzure(config.WithClock(clock))
	require.NoError(t, dst.CosmosDB.Restore(ctx, data))

	restored := newMongoEnvWith(t, dst.CosmosDB)
	ensureRG(t, restored.ts, "sub-1", tsGroup)
	check(t, restored)
}

// TestSDKLibraryDocumentTimestamp reads, through azcosmos, a document the Go
// library wrote without system properties: its _ts is a stored time, so it does
// not move between reads.
func TestSDKLibraryDocumentTimestamp(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(tsStart())
	cosmos := cloudemu.NewAzure(config.WithClock(clock)).CosmosDB
	env := newSQLEnvWith(t, cosmos)

	env.createAccount(t, tsGroup, tsAccount, "eastus")
	env.putDatabase(t, tsGroup, tsAccount, tsDB, nil)
	env.putContainer(t, tsGroup, tsAccount, tsDB, sqlTestContainer(-1), nil)
	require.NoError(t, cosmos.PutItem(ctx, tsAccount+"/"+tsDB+"/"+tsChild, map[string]any{"id": "d1", "pk": "a"}))

	clock.Advance(time.Hour)

	cc, err := newDataPlaneClient(t, env, tsAccount).NewContainer(tsDB, tsChild)
	require.NoError(t, err)

	got, err := cc.ReadItem(ctx, azcosmos.NewPartitionKeyString("a"), "d1", nil)
	require.NoError(t, err)

	var doc struct {
		TS int64 `json:"_ts"`
	}
	require.NoError(t, json.Unmarshal(got.Value, &doc))
	assert.Equal(t, tsStart().Unix(), doc.TS)
}
