package serving

import (
	"encoding/json"
	"fmt"
)

// persistedEndpoints is the exported form of the handler's state: every
// serving endpoint and the id counter, so a new endpoint never takes a
// restored endpoint's id.
type persistedEndpoints struct {
	Endpoints map[string]*endpoint `json:"endpoints"`
	NextID    int64                `json:"nextId"`
}

// ExportState captures every serving endpoint for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedEndpoints{Endpoints: h.items, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks serving: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every serving endpoint with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedEndpoints
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks serving: import: %w", err)
	}

	if in.Endpoints == nil {
		in.Endpoints = map[string]*endpoint{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.items, h.nextID = in.Endpoints, in.NextID

	return nil
}
