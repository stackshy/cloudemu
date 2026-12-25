package synapse

import (
	"encoding/json"
	"fmt"
)

// persistedWorkspaces is the exported form of the handler's state: every
// workspace with its SQL pools, Spark pools and integration runtimes.
type persistedWorkspaces struct {
	Workspaces []*workspaceState `json:"workspaces"`
}

// ExportState captures every workspace for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	all := h.workspaces.SortedValues()
	out := persistedWorkspaces{Workspaces: make([]*workspaceState, 0, len(all))}

	for _, ws := range all {
		c := *ws
		// The admin password is write-only: no read returns it, so no
		// snapshot keeps it.
		c.Props.SQLAdministratorLoginPassword = ""
		out.Workspaces = append(out.Workspaces, &c)
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("synapse: export workspaces: %w", err)
	}

	return raw, nil
}

// ImportState replaces every workspace with the exported set.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedWorkspaces
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("synapse: import workspaces: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.workspaces.Clear()

	for _, ws := range in.Workspaces {
		if ws.SQLPools == nil {
			ws.SQLPools = map[string]*sqlPoolState{}
		}

		if ws.BigDataPools == nil {
			ws.BigDataPools = map[string]*bigDataPoolState{}
		}

		if ws.IntRuntimes == nil {
			ws.IntRuntimes = map[string]*intRuntimeState{}
		}

		h.workspaces.Set(wsKey(ws.Subscription, ws.ResourceGroup, ws.Name), ws)
	}

	return nil
}
