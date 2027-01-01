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

// ForceRebootCache reboots nodes of a cache. The data is lost when every node
// restarts at once: AllNodes, or any reboot of a Basic cache, which has one.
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

	if rebootType == rebootAllNodes || strings.HasPrefix(info.NodeType, skuBasic+"_") {
		return m.FlushAll(ctx, name)
	}

	return nil
}
