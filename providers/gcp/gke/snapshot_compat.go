package gke

import (
	"encoding/json"
)

// legacyClusterFields are fields snapshots written before the typed networkPolicy
// and maintenancePolicy blocks stored as a bool and a start-time string.
type legacyClusterFields struct {
	NetworkPolicy     bool
	MaintenanceWindow string
}

// decodeCluster decodes a stored cluster, migrating an old-format snapshot:
// the NetworkPolicy bool and MaintenanceWindow string become the typed
// networkPolicy and maintenancePolicy blocks, and a cluster without an
// etag/revision gets its first.
func decodeCluster(b []byte) (Cluster, error) {
	var c Cluster

	var legacy legacyClusterFields
	if err := json.Unmarshal(b, &legacy); err != nil {
		return Cluster{}, err
	}

	if err := json.Unmarshal(b, &c); err != nil {
		return Cluster{}, err
	}

	if legacy.NetworkPolicy {
		if _, ok := c.Extra[networkPolicyKey]; !ok {
			c.Extra = withExtra(c.Extra, networkPolicyKey, json.RawMessage(`{"enabled":true}`))
		}
	}

	if legacy.MaintenanceWindow != "" {
		if _, ok := c.Extra[maintenancePolicyKey]; !ok {
			policy, err := json.Marshal(map[string]any{
				"window":          map[string]any{"dailyMaintenanceWindow": map[string]any{"startTime": legacy.MaintenanceWindow}},
				"resourceVersion": maintenanceResourceVersion,
			})
			if err != nil {
				return Cluster{}, err
			}

			c.Extra = withExtra(c.Extra, maintenancePolicyKey, policy)
		}
	}

	if c.Etag == "" {
		bumpEtag(&c)
	}

	return c, nil
}

// loadClusters restores the cluster store from a snapshot, migrating each cluster.
func (m *Mock) loadClusters(data []byte) error {
	var items map[string]json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}

	for k, raw := range items {
		c, err := decodeCluster(raw)
		if err != nil {
			return err
		}

		m.clusters.Set(k, c)
	}

	return nil
}
