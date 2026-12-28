package elasticache

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerlessLifecycle(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	sc, err := m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{
		Name: "Cache1", Engine: "valkey", Description: "d", SubnetIDs: []string{"subnet-1"},
		UsageLimits: &driver.CacheUsageLimits{DataStorage: &driver.UsageLimit{Maximum: 10}, ECPU: &driver.UsageLimit{Maximum: 5000}},
		Tags:        map[string]string{"env": "t"},
	})
	require.NoError(t, err)
	assert.Equal(t, "cache1", sc.Name)
	assert.Equal(t, "available", sc.Status)
	assert.Equal(t, "8", sc.MajorEngineVersion)
	assert.Contains(t, sc.EndpointAddress, ".serverless.use1.cache.amazonaws.com")
	assert.Equal(t, 6380, sc.ReaderPort)
	assert.Equal(t, "sse-elasticache", sc.StorageEncryptionType)

	tags, err := m.ListTags(ctx, sc.ARN)
	require.NoError(t, err)
	assert.Equal(t, "t", tags["env"])

	_, err = m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "cache1", Engine: "valkey"})
	assert.Equal(t, driver.FaultServerlessCacheAlreadyExists, cerrors.ReasonOf(err))

	desc := "new"
	retention := 7
	sc, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{
		Name: "cache1", Description: &desc, SnapshotRetention: &retention,
		UsageLimits: &driver.CacheUsageLimits{ECPU: &driver.UsageLimit{Maximum: 9000}},
	})
	require.NoError(t, err)
	assert.Equal(t, "new", sc.Description)
	assert.Equal(t, 9000, sc.UsageLimits.ECPU.Maximum)
	assert.Equal(t, 10, sc.UsageLimits.DataStorage.Maximum, "unset limits are kept")

	del, err := m.DeleteServerlessCache(ctx, "cache1", "final")
	require.NoError(t, err)
	assert.Equal(t, "deleting", del.Status)

	_, err = m.DescribeServerlessCaches(ctx, "cache1")
	assert.Equal(t, driver.FaultServerlessCacheNotFound, cerrors.ReasonOf(err))

	snaps, err := m.DescribeServerlessCacheSnapshots(ctx, "", "cache1", "")
	require.NoError(t, err)
	require.Len(t, snaps, 1)
	assert.Equal(t, "final", snaps[0].Name)
}

func TestServerlessValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	seven := 36

	tests := []struct {
		name string
		cfg  driver.ServerlessCacheConfig
		code string
	}{
		{"bad engine", driver.ServerlessCacheConfig{Name: "a", Engine: "mysql"}, driver.FaultInvalidParameterValue},
		{"bad name", driver.ServerlessCacheConfig{Name: "1a", Engine: "redis"}, driver.FaultInvalidParameterValue},
		{"storage out of range", driver.ServerlessCacheConfig{Name: "a", Engine: "redis",
			UsageLimits: &driver.CacheUsageLimits{DataStorage: &driver.UsageLimit{Maximum: 9999}}}, driver.FaultInvalidParameterValue},
		{"ecpu below min", driver.ServerlessCacheConfig{Name: "a", Engine: "redis",
			UsageLimits: &driver.CacheUsageLimits{ECPU: &driver.UsageLimit{Maximum: 10}}}, driver.FaultInvalidParameterValue},
		{"min above max", driver.ServerlessCacheConfig{Name: "a", Engine: "redis",
			UsageLimits: &driver.CacheUsageLimits{ECPU: &driver.UsageLimit{Minimum: 5000, Maximum: 2000}}}, driver.FaultInvalidParameterCombination},
		{"retention", driver.ServerlessCacheConfig{Name: "a", Engine: "redis", SnapshotRetention: &seven}, driver.FaultInvalidParameterValue},
		{"snapshot time", driver.ServerlessCacheConfig{Name: "a", Engine: "redis", DailySnapshotTime: "25:99"}, driver.FaultInvalidParameterValue},
		{"missing user group", driver.ServerlessCacheConfig{Name: "a", Engine: "redis", UserGroupID: "g"}, driver.FaultUserGroupNotFound},
		{"memcached user group", driver.ServerlessCacheConfig{Name: "a", Engine: "memcached", UserGroupID: "g"}, driver.FaultInvalidParameterCombination},
		{"connection type", driver.ServerlessCacheConfig{Name: "a", Engine: "redis", ConnectionType: "x"}, driver.FaultInvalidParameterValue},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := m.CreateServerlessCache(ctx, &tt.cfg)
			assert.Equal(t, tt.code, cerrors.ReasonOf(err))
		})
	}
}

func TestServerlessSettleStates(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAsyncSettle()))

	sc, err := m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "s", Engine: "redis"})
	require.NoError(t, err)
	assert.Equal(t, "creating", sc.Status)

	_, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{Name: "s"})
	assert.Equal(t, driver.FaultInvalidServerlessCacheState, cerrors.ReasonOf(err))

	_, err = m.CreateServerlessCacheSnapshot(ctx, "snap", "s", "", nil)
	assert.Equal(t, driver.FaultInvalidServerlessCacheState, cerrors.ReasonOf(err))

	_, err = m.DeleteServerlessCache(ctx, "s", "")
	assert.Equal(t, driver.FaultInvalidServerlessCacheState, cerrors.ReasonOf(err))

	fc.Advance(10 * time.Minute)

	got, err := m.DescribeServerlessCaches(ctx, "s")
	require.NoError(t, err)
	assert.Equal(t, "available", got[0].Status)

	sc, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{Name: "s"})
	require.NoError(t, err)
	assert.Equal(t, "modifying", sc.Status)
}

func TestServerlessUserGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mkUser(t, m, "dflt", "default")

	_, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"dflt"}})
	require.NoError(t, err)

	_, err = m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "s", Engine: "valkey", UserGroupID: "g"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err), "engine mismatch")

	sc, err := m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "s", Engine: "redis", UserGroupID: "g"})
	require.NoError(t, err)
	assert.Equal(t, "g", sc.UserGroupID)

	groups, _ := m.DescribeUserGroups(ctx, "g")
	assert.Equal(t, []string{"s"}, groups[0].ServerlessCaches)

	_, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{Name: "s", RemoveUserGroup: true, UserGroupID: "g"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))

	sc, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{Name: "s", RemoveUserGroup: true})
	require.NoError(t, err)
	assert.Empty(t, sc.UserGroupID)

	_, err = m.ModifyServerlessCache(ctx, &driver.ServerlessCacheChange{Name: "s", Engine: "memcached"})
	assert.Equal(t, driver.FaultInvalidParameterCombination, cerrors.ReasonOf(err))
}

func TestServerlessSnapshots(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "s", Engine: "redis"})
	require.NoError(t, err)

	snap, err := m.CreateServerlessCacheSnapshot(ctx, "Snap1", "s", "", map[string]string{"a": "b"})
	require.NoError(t, err)
	assert.Equal(t, "snap1", snap.Name)
	assert.Equal(t, "manual", snap.SnapshotType)
	assert.Equal(t, "s", snap.CacheName)

	_, err = m.CreateServerlessCacheSnapshot(ctx, "snap1", "s", "", nil)
	assert.Equal(t, driver.FaultServerlessSnapshotAlreadyExists, cerrors.ReasonOf(err))

	_, err = m.CreateServerlessCacheSnapshot(ctx, "x", "nope", "", nil)
	assert.Equal(t, driver.FaultServerlessCacheNotFound, cerrors.ReasonOf(err))

	cp, err := m.CopyServerlessCacheSnapshot(ctx, "snap1", "copy1", "key-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "key-1", cp.KmsKeyID)
	assert.NotEqual(t, snap.ARN, cp.ARN)

	_, err = m.CopyServerlessCacheSnapshot(ctx, "snap1", "copy1", "", nil)
	assert.Equal(t, driver.FaultServerlessSnapshotAlreadyExists, cerrors.ReasonOf(err))

	_, err = m.CopyServerlessCacheSnapshot(ctx, "nope", "c2", "", nil)
	assert.Equal(t, driver.FaultServerlessSnapshotNotFound, cerrors.ReasonOf(err))

	ex, err := m.ExportServerlessCacheSnapshot(ctx, "snap1", "bucket")
	require.NoError(t, err)
	assert.Equal(t, "exporting", ex.Status)

	_, err = m.ExportServerlessCacheSnapshot(ctx, "snap1", "")
	assert.Equal(t, driver.FaultInvalidParameterValue, cerrors.ReasonOf(err))

	list, err := m.DescribeServerlessCacheSnapshots(ctx, "", "s", "manual")
	require.NoError(t, err)
	assert.Len(t, list, 2)

	_, err = m.DescribeServerlessCacheSnapshots(ctx, "", "ghost", "")
	assert.Equal(t, driver.FaultServerlessCacheNotFound, cerrors.ReasonOf(err))

	_, err = m.DescribeServerlessCacheSnapshots(ctx, "ghost", "", "")
	assert.Equal(t, driver.FaultServerlessSnapshotNotFound, cerrors.ReasonOf(err))

	del, err := m.DeleteServerlessCacheSnapshot(ctx, "copy1")
	require.NoError(t, err)
	assert.Equal(t, "deleting", del.Status)

	_, err = m.DeleteServerlessCacheSnapshot(ctx, "copy1")
	assert.Equal(t, driver.FaultServerlessSnapshotNotFound, cerrors.ReasonOf(err))

	_, err = m.DeleteServerlessCache(ctx, "s", "snap1")
	assert.Equal(t, driver.FaultServerlessSnapshotAlreadyExists, cerrors.ReasonOf(err))
}

func TestRegionShort(t *testing.T) {
	for in, want := range map[string]string{
		"us-east-1": "use1", "eu-west-2": "euw2", "ap-southeast-1": "apse1", "ap-northeast-3": "apne3", "eu-central-1": "euc1",
	} {
		assert.Equal(t, want, regionShort(in), in)
	}
}
