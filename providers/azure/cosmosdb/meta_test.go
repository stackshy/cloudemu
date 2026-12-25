package cosmosdb

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestScriptLifecycle(t *testing.T) {
	s := NewMeta()
	sp := &Script{ID: "sp1", Body: "function () {}"}

	got, created, err := s.PutScript("acc/db/c", ScriptStoredProcedure, sp, ScriptCreate, 10)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, int64(1), got.Version)

	_, _, err = s.PutScript("acc/db/c", ScriptStoredProcedure, sp, ScriptCreate, 11)
	assert.True(t, cerrors.IsAlreadyExists(err))

	got, created, err = s.PutScript("acc/db/c", ScriptStoredProcedure, sp, ScriptReplace, 12)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, int64(2), got.Version)
	assert.Equal(t, int64(12), got.TS)

	_, _, err = s.PutScript("acc/db/c", ScriptUDF, &Script{ID: "u1", Body: "x"}, ScriptReplace, 1)
	assert.True(t, cerrors.IsNotFound(err))

	// Same id, different family: separate resources.
	_, _, err = s.PutScript("acc/db/c", ScriptUDF, &Script{ID: "sp1", Body: "x"}, ScriptUpsert, 1)
	require.NoError(t, err)
	assert.Len(t, s.ListScripts("acc/db/c", ScriptStoredProcedure), 1)
	assert.Len(t, s.ListScripts("acc/db/c", ScriptUDF), 1)

	require.NoError(t, s.DeleteScript("acc/db/c", ScriptStoredProcedure, "sp1"))
	_, err = s.GetScript("acc/db/c", ScriptStoredProcedure, "sp1")
	assert.True(t, cerrors.IsNotFound(err))

	s.DeleteContainer("acc/db/c")
	assert.Empty(t, s.ListScripts("acc/db/c", ScriptUDF))
}

func TestScriptValidation(t *testing.T) {
	tests := []struct {
		name string
		kind ScriptKind
		sc   Script
	}{
		{"no id", ScriptStoredProcedure, Script{Body: "x"}},
		{"no body", ScriptUDF, Script{ID: "u"}},
		{"bad trigger type", ScriptTrigger, Script{ID: "t", Body: "x", TriggerType: "During", TriggerOperation: "All"}},
		{"bad trigger op", ScriptTrigger, Script{ID: "t", Body: "x", TriggerType: "Pre", TriggerOperation: "Read"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := NewMeta().PutScript("db/c", tc.kind, &tc.sc, ScriptCreate, 1)
			assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
		})
	}
}

// TestMetaSnapshotRoundTrip checks that databases, offers, container settings,
// RBAC and scripts survive a provider snapshot and restore.
func TestMetaSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	meta := src.Meta()
	ttl := int32(60)

	meta.RegisterDatabase("acc1/db1")
	meta.SetOffer("acc1/db1/c1", Offer{Autoscale: true, AutoscaleMax: 4000})
	meta.SetContainerSettings("acc1/db1/c1", ContainerSettings{
		DefaultTTL: &ttl, UniqueKeys: [][]string{{"/email"}}, IndexingPolicy: map[string]any{"indexingMode": "consistent"},
	})
	meta.SetMongoSettings("acc1/db1/m1", MongoCollectionSettings{
		ShardKey: map[string]string{"k": "Hash"}, Indexes: json.RawMessage(`[{"key":{"keys":["_id"]}}]`),
	})
	_, _, err := meta.PutRoleDefinition("acc1", testAccountID, customRole())
	require.NoError(t, err)
	_, _, err = meta.PutScript("acc1/db1/c1", ScriptTrigger,
		&Script{ID: "t1", Body: "x", TriggerType: "Pre", TriggerOperation: "Create"}, ScriptCreate, 5)
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	got := dst.Meta()
	assert.True(t, got.DatabaseExists("acc1/db1"))

	offer, ok := got.Offer("acc1/db1/c1")
	require.True(t, ok)
	assert.Equal(t, int32(4000), offer.AutoscaleMax)

	cs := got.ContainerSettings("acc1/db1/c1")
	require.NotNil(t, cs.DefaultTTL)
	assert.Equal(t, ttl, *cs.DefaultTTL)
	assert.Equal(t, [][]string{{"/email"}}, cs.UniqueKeys)
	assert.Equal(t, "consistent", cs.IndexingPolicy["indexingMode"])

	ms, ok := got.MongoSettings("acc1/db1/m1")
	require.True(t, ok)
	assert.Equal(t, "Hash", ms.ShardKey["k"])
	assert.JSONEq(t, `[{"key":{"keys":["_id"]}}]`, string(ms.Indexes))

	_, err = got.GetRoleDefinition("acc1", testAccountID, testRoleID)
	require.NoError(t, err)

	sc, err := got.GetScript("acc1/db1/c1", ScriptTrigger, "t1")
	require.NoError(t, err)
	assert.Equal(t, "Pre", sc.TriggerType)
}

func TestMetaPurgeAccount(t *testing.T) {
	s := NewMeta()
	s.RegisterDatabase("acc1/db1")
	s.RegisterDatabase("acc10/db1")
	s.SetOffer("acc1/db1", Offer{Throughput: 400})
	s.SetOffer("acc10/db1", Offer{Throughput: 400})

	s.PurgeAccount("acc1")
	s.PurgeAccount("")

	assert.False(t, s.DatabaseExists("acc1/db1"))
	assert.True(t, s.DatabaseExists("acc10/db1"))
	_, ok := s.Offer("acc10/db1")
	assert.True(t, ok)
	assert.Equal(t, []string{"acc10/db1"}, s.OfferKeys())
}

func TestOfferUpdatedAtUsesClock(t *testing.T) {
	m := newTestMock()

	m.Meta().SetOffer("acc1/db1/c1", Offer{Throughput: 400})

	offer, ok := m.Meta().Offer("acc1/db1/c1")
	require.True(t, ok)
	assert.Equal(t, m.opts.Clock.Now().UTC(), offer.UpdatedAt)

	// A Meta built without a clock leaves the time as given.
	bare := NewMeta()
	bare.SetOffer("k", Offer{Throughput: 400})

	offer, _ = bare.Offer("k")
	assert.True(t, offer.UpdatedAt.IsZero())
}
