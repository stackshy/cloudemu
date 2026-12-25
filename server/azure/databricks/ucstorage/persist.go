package ucstorage

import (
	"encoding/json"
	"fmt"
	"maps"
)

// persistedStorage is the exported form of the handler's state: every
// metastore, external location, storage credential and volume.
type persistedStorage struct {
	Metastores  map[string]*metastore         `json:"metastores"`
	ExtLocs     map[string]*externalLocation  `json:"externalLocations"`
	Credentials map[string]*storageCredential `json:"storageCredentials"`
	Volumes     map[string]*volume            `json:"volumes"`
}

// ExportState captures the Unity Catalog storage objects for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedStorage{Metastores: h.metastores, ExtLocs: h.extLocs, Credentials: h.credentials, Volumes: h.volumes})
	if err != nil {
		return nil, fmt.Errorf("databricks unity catalog storage: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the Unity Catalog storage objects with the exported
// ones.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedStorage
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks unity catalog storage: import: %w", err)
	}

	fresh := New()

	h.mu.Lock()
	defer h.mu.Unlock()

	h.metastores, h.extLocs, h.credentials, h.volumes = fresh.metastores, fresh.extLocs, fresh.credentials, fresh.volumes
	maps.Copy(h.metastores, in.Metastores)
	maps.Copy(h.extLocs, in.ExtLocs)
	maps.Copy(h.credentials, in.Credentials)
	maps.Copy(h.volumes, in.Volumes)

	return nil
}
