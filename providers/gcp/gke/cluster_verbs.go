package gke

import (
	"context"
	"encoding/json"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

const (
	networkPolicyKey     = "networkPolicy"
	maintenancePolicyKey = "maintenancePolicy"

	// maintenanceResourceVersion is the fixed resourceVersion GKE stamps on a
	// maintenance policy it stores.
	maintenanceResourceVersion = "e3b0c442"
)

// UpdateMaster implements :updateMaster: upgrade the control plane to version
// (an exact version, a prefix alias, or "latest").
func (m *Mock) UpdateMaster(_ context.Context, location, name, version string) (*gkedriver.Operation, error) {
	if version == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'master_version': must be set.")
	}

	channel, current, err := m.versionContext(location, name)
	if err != nil {
		return nil, err
	}

	resolved, err := resolveMasterTarget(version, channel, current)
	if err != nil {
		return nil, err
	}

	return m.mutateClusterOp("UPGRADE_MASTER", location, name, func(c *gkedriver.Cluster) {
		c.MasterVersion = resolved
		m.syncK8sVersionLocked(clusterKey(location, name), resolved)
	})
}

// SetAddons implements :setAddons: the supplied addons replace their entries,
// the rest keep their value.
func (m *Mock) SetAddons(
	_ context.Context, location, name string, addons map[string]json.RawMessage,
) (*gkedriver.Operation, error) {
	if len(addons) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'addons_config': must be set.")
	}

	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.AddonsConfig = mergeAddons(c.AddonsConfig, addons)
	})
}

// SetLocations implements :setLocations: the cluster and every node pool move to
// the given zones.
func (m *Mock) SetLocations(ctx context.Context, location, name string, locations []string) (*gkedriver.Operation, error) {
	return m.withGroupsResynced(ctx, location, name, func() (*gkedriver.Operation, error) {
		return m.moveCluster(location, name, locations)
	})
}

// moveCluster validates and stores the new zones of a cluster and its pools.
func (m *Mock) moveCluster(location, name string, locations []string) (*gkedriver.Operation, error) {
	if len(locations) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'locations': must name at least one zone.")
	}

	if err := validateLocations(location, locations); err != nil {
		return nil, err
	}

	if err := m.checkLocationsLimit(location, name, locations); err != nil {
		return nil, err
	}

	op, err := m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.Locations = append([]string(nil), locations...)
	})
	if err != nil {
		return nil, err
	}

	m.setPoolLocations(location, name, locations)

	return op, nil
}

// checkLocationsLimit checks the node limits for a cluster moved to locations.
func (m *Mock) checkLocationsLimit(location, name string, locations []string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.checkResizeLocked(location, name, func(np *gkedriver.NodePool) { np.Locations = locations })
}

// setPoolLocations moves every node pool of the cluster to locations.
func (m *Mock) setPoolLocations(location, clusterName string, locations []string) {
	defer m.syncNodes(location, clusterName)

	m.mu.Lock()
	defer m.mu.Unlock()

	prefix := location + "/" + clusterName + "/"
	for _, k := range sortedKeys(m.nodePools) {
		if !hasPrefix(k, prefix) {
			continue
		}

		if np, ok := m.nodePools.Get(k); ok {
			np.Locations = append([]string(nil), locations...)
			m.nodePools.Set(k, np)
		}
	}
}

// SetNetworkPolicy implements :setNetworkPolicy.
func (m *Mock) SetNetworkPolicy(_ context.Context, location, name string, np gkedriver.NetworkPolicy) (*gkedriver.Operation, error) {
	raw, err := json.Marshal(np)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid networkPolicy: %v", err)
	}

	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.Extra = withExtra(c.Extra, networkPolicyKey, raw)
	})
}

// SetMaintenancePolicy implements :setMaintenancePolicy. policy is the raw
// maintenancePolicy object; GKE stamps a resourceVersion on what it stores.
func (m *Mock) SetMaintenancePolicy(
	_ context.Context, location, name string, policy json.RawMessage,
) (*gkedriver.Operation, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(policy, &obj); err != nil || obj == nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for field 'maintenance_policy': must be an object.")
	}

	if _, ok := obj["resourceVersion"]; !ok {
		obj["resourceVersion"] = json.RawMessage(`"` + maintenanceResourceVersion + `"`)
	}

	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid maintenancePolicy: %v", err)
	}

	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.Extra = withExtra(c.Extra, maintenancePolicyKey, raw)
	})
}

// withExtra returns a copy of extra with key set to raw.
func withExtra(extra map[string]json.RawMessage, key string, raw json.RawMessage) map[string]json.RawMessage {
	out := maps.Clone(extra)
	if out == nil {
		out = map[string]json.RawMessage{}
	}

	out[key] = raw

	return out
}
