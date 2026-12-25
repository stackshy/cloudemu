package gitcredentials

import (
	"encoding/json"
	"fmt"
)

// persistedCredentials is the exported form of the handler's state: every
// credential and the id counter, so a new credential never takes a restored
// one's id.
type persistedCredentials struct {
	Credentials map[int64]*credential `json:"credentials"`
	NextID      int64                 `json:"nextId"`
}

// ExportState captures every git credential for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedCredentials{Credentials: h.store, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks git credentials: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every git credential with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	in := persistedCredentials{NextID: 1}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks git credentials: import: %w", err)
	}

	if in.Credentials == nil {
		in.Credentials = map[int64]*credential{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.store, h.nextID = in.Credentials, in.NextID

	return nil
}
