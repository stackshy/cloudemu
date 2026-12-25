package sqlwarehouses

import (
	"encoding/json"
	"fmt"
)

// persistedWarehouses is the exported form of the handler's state: every
// warehouse and the id counter, so a new warehouse never takes a restored
// warehouse's id.
type persistedWarehouses struct {
	Warehouses map[string]*warehouse `json:"warehouses"`
	NextID     int                   `json:"nextId"`
}

// ExportState captures every SQL warehouse for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedWarehouses{Warehouses: h.items, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks sql warehouses: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every SQL warehouse with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedWarehouses
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks sql warehouses: import: %w", err)
	}

	if in.Warehouses == nil {
		in.Warehouses = map[string]*warehouse{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.items, h.nextID = in.Warehouses, in.NextID

	return nil
}
