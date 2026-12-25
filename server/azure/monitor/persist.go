package monitor

import (
	"encoding/json"
	"fmt"

	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
)

// legacyResource is one alert, action group or autoscale setting as snapshots
// taken before the insights store kept them.
type legacyResource struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Kind          string            `json:"kind"`
	Name          string            `json:"name"`
	Location      string            `json:"location,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Properties    map[string]any    `json:"properties,omitempty"`
}

// ExportState writes nothing: the resources are persisted by the insights
// store. The handler stays registered so older snapshots still load.
func (*Handler) ExportState(_ bool) (json.RawMessage, error) {
	return json.RawMessage("[]"), nil
}

// ImportState loads resources from a snapshot taken when this handler kept
// them, adding them to the insights store.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in []legacyResource
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("monitor: import resources: %w", err)
	}

	out := make([]*insightsprov.Resource, 0, len(in))

	for i := range in {
		r := &in[i]
		out = append(out, &insightsprov.Resource{
			Subscription: r.Subscription, ResourceGroup: r.ResourceGroup, Type: r.Kind, Name: r.Name,
			Location: r.Location, Tags: r.Tags, Properties: r.Properties,
		})
	}

	h.store.Import(out, nil)

	return nil
}

// ExportState writes nothing: diagnostic settings are persisted by the insights
// store. The handler stays registered so older snapshots still load.
func (*DiagnosticSettingsHandler) ExportState(_ bool) (json.RawMessage, error) {
	return json.RawMessage("[]"), nil
}

// ImportState loads diagnostic settings from a snapshot taken when this
// handler kept them.
func (h *DiagnosticSettingsHandler) ImportState(raw json.RawMessage) error {
	var in []*insightsprov.DiagnosticSetting
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("monitor: import diagnostic settings: %w", err)
	}

	h.store.Import(nil, in)

	return nil
}
