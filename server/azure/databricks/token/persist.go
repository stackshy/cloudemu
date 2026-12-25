package token

import (
	"encoding/json"
	"fmt"
)

// persistedTokens is the exported form of the handler's state: every token
// and the id counter, so a new token never takes a restored token's id.
type persistedTokens struct {
	Tokens map[string]tokenInfo `json:"tokens"`
	NextID int64                `json:"nextId"`
}

// ExportState captures every token for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedTokens{Tokens: h.tokens, NextID: h.nextID})
	if err != nil {
		return nil, fmt.Errorf("databricks tokens: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every token with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedTokens
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks tokens: import: %w", err)
	}

	if in.Tokens == nil {
		in.Tokens = map[string]tokenInfo{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.tokens, h.nextID = in.Tokens, in.NextID

	return nil
}
