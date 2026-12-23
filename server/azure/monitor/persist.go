package monitor

import (
	"encoding/json"
	"fmt"
)

// storedResource is one alert, action group or autoscale setting with the key
// fields a JSON object key cannot carry.
type storedResource struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Kind          string            `json:"kind"`
	Name          string            `json:"name"`
	Location      string            `json:"location,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Properties    map[string]any    `json:"properties,omitempty"`
}

// ExportState captures every stored alert, action group and autoscale setting.
func (h *Handler) ExportState() (json.RawMessage, error) {
	h.store.mu.RLock()
	defer h.store.mu.RUnlock()

	out := make([]storedResource, 0, len(h.store.m))

	for k, v := range h.store.m {
		out = append(out, storedResource{
			Subscription: k.subscription, ResourceGroup: k.resourceGroup, Kind: k.kind, Name: k.name,
			Location: v.Location, Tags: v.Tags, Properties: v.Properties,
		})
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("monitor: export resources: %w", err)
	}

	return raw, nil
}

// ImportState replaces the stored resources with the exported set. Alarms the
// alerts registered with the monitoring driver are restored with the driver.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in []storedResource
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("monitor: import resources: %w", err)
	}

	h.store.mu.Lock()
	defer h.store.mu.Unlock()

	h.store.m = make(map[resourceKey]*armResource, len(in))

	for i := range in {
		r := &in[i]
		h.store.m[resourceKey{subscription: r.Subscription, resourceGroup: r.ResourceGroup, kind: r.Kind, name: r.Name}] =
			&armResource{Location: r.Location, Tags: r.Tags, Properties: r.Properties}
	}

	return nil
}

// persistedDiagSetting is one diagnostic setting on one target resource.
type persistedDiagSetting struct {
	ResourceURI string         `json:"resourceUri"`
	Name        string         `json:"name"`
	Properties  map[string]any `json:"properties"`
}

// ExportState captures every diagnostic setting.
func (h *DiagnosticSettingsHandler) ExportState() (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var out []persistedDiagSetting

	for uri, byName := range h.m {
		for name, props := range byName {
			out = append(out, persistedDiagSetting{ResourceURI: uri, Name: name, Properties: props})
		}
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("monitor: export diagnostic settings: %w", err)
	}

	return raw, nil
}

// ImportState replaces the diagnostic settings with the exported set.
func (h *DiagnosticSettingsHandler) ImportState(raw json.RawMessage) error {
	var in []persistedDiagSetting
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("monitor: import diagnostic settings: %w", err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.m = make(map[string]map[string]map[string]any)

	for _, s := range in {
		if h.m[s.ResourceURI] == nil {
			h.m[s.ResourceURI] = make(map[string]map[string]any)
		}

		h.m[s.ResourceURI][s.Name] = s.Properties
	}

	return nil
}
