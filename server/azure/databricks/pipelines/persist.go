package pipelines

import (
	"encoding/json"
	"fmt"
)

// persistedPipelines is the exported form of the handler's state: every
// pipeline and the pipeline and update id counters, so new ids never repeat
// restored ones.
type persistedPipelines struct {
	Pipelines map[string]*pipeline `json:"pipelines"`
	NextID    int                  `json:"nextId"`
	UpdateID  int                  `json:"updateId"`
}

// ExportState captures every pipeline for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedPipelines{Pipelines: h.items, NextID: h.nextID, UpdateID: h.updateID})
	if err != nil {
		return nil, fmt.Errorf("databricks pipelines: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every pipeline with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedPipelines
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks pipelines: import: %w", err)
	}

	if in.Pipelines == nil {
		in.Pipelines = map[string]*pipeline{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.items, h.nextID, h.updateID = in.Pipelines, in.NextID, in.UpdateID

	return nil
}
