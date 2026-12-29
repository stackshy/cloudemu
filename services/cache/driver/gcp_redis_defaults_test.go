package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestGCPRedisDefaults(t *testing.T) {
	assert.Equal(t, "BASIC", GCPRedisTierOf(&CacheInfo{}))
	assert.Equal(t, "STANDARD_HA", GCPRedisTierOf(&CacheInfo{NodeType: "STANDARD_HA"}))
	assert.Equal(t, "projects/p/global/networks/default", GCPRedisNetwork("p", ""))
	assert.Equal(t, "projects/p/global/networks/n", GCPRedisNetwork("p", "n"))
	assert.Equal(t, "projects/q/global/networks/n", GCPRedisNetwork("p", "projects/q/global/networks/n"))
	assert.Equal(t, "DIRECT_PEERING", GCPRedisConnectMode(""))
	assert.Equal(t, "PRIVATE_SERVICE_ACCESS", GCPRedisConnectMode("PRIVATE_SERVICE_ACCESS"))
	assert.Equal(t, "READY", GCPRedisState(""))
	assert.Equal(t, "READY", GCPRedisState("ready"))
	assert.Equal(t, "FAILING_OVER", GCPRedisState("FAILING_OVER"))
}

func TestCheckGCPRedisScope(t *testing.T) {
	stored := &CacheInfo{Name: "c", Scope: scope.Scope{Project: "p"}, Tags: map[string]string{RedisLocationTag: "us-central1"}}

	require.NoError(t, CheckGCPRedisScope(stored, "p", "us-central1"))
	require.NoError(t, CheckGCPRedisScope(&CacheInfo{Name: "c"}, "p", "us-central1"))

	assert.True(t, cerrors.IsNotFound(CheckGCPRedisScope(stored, "p", "us-east1")))
	assert.True(t, cerrors.IsNotFound(CheckGCPRedisScope(stored, "q", "us-central1")))
}
