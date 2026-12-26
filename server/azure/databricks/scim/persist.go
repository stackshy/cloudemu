package scim

import (
	"encoding/json"
	"fmt"
	"maps"
)

// persistedDirectory is the exported form of the handler's state: every user,
// group and service principal, and the id counter, so a new principal never
// takes a restored one's id.
type persistedDirectory struct {
	Users             map[string]*userJSON             `json:"users"`
	Groups            map[string]*groupJSON            `json:"groups"`
	ServicePrincipals map[string]*servicePrincipalJSON `json:"servicePrincipals"`
	NextID            int64                            `json:"nextId"`
}

// ExportState captures the SCIM directory for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedDirectory{
		Users: h.users, Groups: h.groups, ServicePrincipals: h.servicePrincipals, NextID: h.nextID,
	})
	if err != nil {
		return nil, fmt.Errorf("databricks scim: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the SCIM directory with the exported one.
func (h *Handler) ImportState(raw json.RawMessage) error {
	fresh := New(nil)

	in := persistedDirectory{NextID: fresh.nextID}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks scim: import: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.users, h.groups, h.servicePrincipals, h.nextID = fresh.users, fresh.groups, fresh.servicePrincipals, in.NextID
	maps.Copy(h.users, in.Users)
	maps.Copy(h.groups, in.Groups)
	maps.Copy(h.servicePrincipals, in.ServicePrincipals)

	return nil
}
