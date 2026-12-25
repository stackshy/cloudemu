package kusto

import (
	"encoding/json"
	"fmt"
)

// persistedClusters is the exported form of the control-plane state: every
// cluster with its databases. The query data plane keeps its tables on the
// DataPlaneHandler and is not part of it.
type persistedClusters struct {
	Clusters []*clusterState `json:"clusters"`
}

// ExportState captures every cluster for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	out := persistedClusters{}

	for _, k := range h.clusters.Keys() {
		if c, ok := h.clusters.Get(k); ok {
			out.Clusters = append(out.Clusters, c)
		}
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("kusto: export clusters: %w", err)
	}

	return raw, nil
}

// ImportState replaces every cluster with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedClusters
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("kusto: import clusters: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.clusters.Clear()

	for _, c := range in.Clusters {
		if c.Databases == nil {
			c.Databases = map[string]*databaseState{}
		}

		h.clusters.Set(clusterKey(c.Subscription, c.ResourceGroup, c.Name), c)
	}

	return nil
}
