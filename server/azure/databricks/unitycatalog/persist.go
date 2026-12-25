package unitycatalog

import (
	"encoding/json"
	"fmt"
	"maps"
)

// persistedCatalog is the exported form of the handler's state: every
// catalog, schema and table.
type persistedCatalog struct {
	Catalogs map[string]*catalog `json:"catalogs"`
	Schemas  map[string]*schema  `json:"schemas"`
	Tables   map[string]*table   `json:"tables"`
}

// ExportState captures the catalog tree for a snapshot.
func (h *Handler) ExportState(_ bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	raw, err := json.Marshal(persistedCatalog{Catalogs: h.catalogs, Schemas: h.schemas, Tables: h.tables})
	if err != nil {
		return nil, fmt.Errorf("databricks unity catalog: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the catalog tree with the exported one.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedCatalog
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks unity catalog: import: %w", err)
	}

	fresh := New()

	h.mu.Lock()
	defer h.mu.Unlock()

	h.catalogs, h.schemas, h.tables = fresh.catalogs, fresh.schemas, fresh.tables

	maps.Copy(h.catalogs, in.Catalogs)
	maps.Copy(h.schemas, in.Schemas)
	maps.Copy(h.tables, in.Tables)

	return nil
}
