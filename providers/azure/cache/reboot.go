package cache

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The nodes Redis Force Reboot can name.
const (
	rebootAllNodes      = "AllNodes"
	rebootPrimaryNode   = "PrimaryNode"
	rebootSecondaryNode = "SecondaryNode"
	skuBasic            = "Basic"
)

// ForceRebootCache reboots nodes of a cache. A reboot is no flush: a cache with
// a replica keeps its data, even when both nodes restart. A Basic cache has one
// node and no replica, so a reboot of its primary loses the data.
// https://learn.microsoft.com/azure/azure-cache-for-redis/cache-administration
func (m *Mock) ForceRebootCache(ctx context.Context, name string, in scope.Scope, rebootType string, shardID *int) error {
	switch rebootType {
	case rebootAllNodes, rebootPrimaryNode, rebootSecondaryNode:
	default:
		return errors.Newf(errors.InvalidArgument, "rebootType %q must be %s, %s or %s",
			rebootType, rebootPrimaryNode, rebootSecondaryNode, rebootAllNodes)
	}

	info, err := m.GetCacheInScope(ctx, name, in)
	if err != nil {
		return err
	}

	if shardID != nil && info.ShardCount > 0 && (*shardID < 0 || *shardID >= info.ShardCount) {
		return errors.Newf(errors.InvalidArgument, "shardId %d is out of range: the cache has %d shards",
			*shardID, info.ShardCount)
	}

	if rebootType != rebootSecondaryNode && strings.HasPrefix(info.NodeType, skuBasic+"_") {
		return m.FlushAll(ctx, name)
	}

	return nil
}
