package wsfs

import (
	"encoding/json"
	"fmt"
)

// persistedTree is the exported form of the handler's state: every object
// with its contents and the object id counter, so a new object never takes a
// restored object's id.
type persistedTree struct {
	Objects map[string]*object `json:"objects"`
	NextID  int64              `json:"nextId"`
}

// ExportState captures the workspace tree for a snapshot.
func (h *Handler) ExportState() (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedTree{Objects: h.objects, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks workspace: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the workspace tree with the exported one. A tree
// without the root directory gets a new one.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedTree
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks workspace: import: %w", err)
	}

	fresh := New()

	if in.Objects == nil {
		in.Objects = map[string]*object{}
	}

	if _, ok := in.Objects["/"]; !ok {
		in.Objects["/"] = fresh.objects["/"]
		in.NextID = max(in.NextID, fresh.nextID)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.objects, h.nextID = in.Objects, in.NextID

	return nil
}
