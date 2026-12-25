package secrets

import (
	"encoding/json"
	"fmt"
)

// persistedScopes is the exported form of the handler's state: every scope
// with its secrets and ACLs.
type persistedScopes struct {
	Scopes map[string]*scope `json:"scopes"`
}

// ExportState captures every secret scope for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedScopes{Scopes: h.scopes})
	if err != nil {
		return nil, fmt.Errorf("databricks secrets: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces every secret scope with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedScopes
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks secrets: import: %w", err)
	}

	if in.Scopes == nil {
		in.Scopes = map[string]*scope{}
	}

	for _, sc := range in.Scopes {
		if sc.Secrets == nil {
			sc.Secrets = map[string]secretEntry{}
		}

		if sc.ACLs == nil {
			sc.ACLs = map[string]string{}
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.scopes = in.Scopes

	return nil
}
