package repos

import (
	"encoding/json"
	"fmt"
)

// persistedRepos is the exported form of the handler's state: every repo and
// the id counter, so a new repo never takes a restored repo's id.
type persistedRepos struct {
	Repos  map[int64]*repo `json:"repos"`
	NextID int64           `json:"nextId"`
}

// ExportState captures every repo for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedRepos{Repos: h.repos, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks repos: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every repo with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	in := persistedRepos{NextID: 1}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks repos: import: %w", err)
	}

	if in.Repos == nil {
		in.Repos = map[int64]*repo{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.repos, h.nextID = in.Repos, in.NextID

	return nil
}
