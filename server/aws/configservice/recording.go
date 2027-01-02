package configservice

import cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"

type recordingGroupJSON struct {
	AllSupported               bool     `json:"allSupported"`
	IncludeGlobalResourceTypes bool     `json:"includeGlobalResourceTypes"`
	ResourceTypes              []string `json:"resourceTypes"`
	RecordingStrategy          *struct {
		UseOnly string `json:"useOnly,omitempty"`
	} `json:"recordingStrategy,omitempty"`
	ExclusionByResourceTypes *struct {
		ResourceTypes []string `json:"resourceTypes"`
	} `json:"exclusionByResourceTypes,omitempty"`
}

func (g *recordingGroupJSON) toDriver() *cfgdriver.RecordingGroup {
	if g == nil {
		return nil
	}

	out := &cfgdriver.RecordingGroup{
		AllSupported:               g.AllSupported,
		IncludeGlobalResourceTypes: g.IncludeGlobalResourceTypes,
		ResourceTypes:              g.ResourceTypes,
	}

	if g.RecordingStrategy != nil {
		out.RecordingStrategy = g.RecordingStrategy.UseOnly
	}

	if g.ExclusionByResourceTypes != nil {
		out.ExclusionByResources = g.ExclusionByResourceTypes.ResourceTypes
	}

	return out
}

func recordingGroupToWire(g *cfgdriver.RecordingGroup) *recordingGroupJSON {
	if g == nil {
		return nil
	}

	out := &recordingGroupJSON{
		AllSupported:               g.AllSupported,
		IncludeGlobalResourceTypes: g.IncludeGlobalResourceTypes,
		ResourceTypes:              orEmpty(g.ResourceTypes),
	}

	if g.RecordingStrategy != "" {
		out.RecordingStrategy = &struct {
			UseOnly string `json:"useOnly,omitempty"`
		}{UseOnly: g.RecordingStrategy}
	}

	// Config always reports the exclusion list, empty unless the group uses the
	// exclusion strategy.
	out.ExclusionByResourceTypes = &struct {
		ResourceTypes []string `json:"resourceTypes"`
	}{ResourceTypes: orEmpty(g.ExclusionByResources)}

	return out
}

// orEmpty makes a missing list encode as [] instead of null.
func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}

	return in
}

type recordingModeOverrideJSON struct {
	Description        string   `json:"description,omitempty"`
	ResourceTypes      []string `json:"resourceTypes,omitempty"`
	RecordingFrequency string   `json:"recordingFrequency,omitempty"`
}

type recordingModeJSON struct {
	RecordingFrequency     string                      `json:"recordingFrequency,omitempty"`
	RecordingModeOverrides []recordingModeOverrideJSON `json:"recordingModeOverrides,omitempty"`
}

func (m *recordingModeJSON) toDriver() *cfgdriver.RecordingMode {
	if m == nil {
		return nil
	}

	out := &cfgdriver.RecordingMode{RecordingFrequency: m.RecordingFrequency}

	for i := range m.RecordingModeOverrides {
		o := m.RecordingModeOverrides[i]
		out.RecordingModeOverrides = append(out.RecordingModeOverrides, cfgdriver.RecordingModeOverride{
			Description:        o.Description,
			ResourceTypes:      o.ResourceTypes,
			RecordingFrequency: o.RecordingFrequency,
		})
	}

	return out
}

func recordingModeToWire(m *cfgdriver.RecordingMode) *recordingModeJSON {
	if m == nil {
		return nil
	}

	out := &recordingModeJSON{RecordingFrequency: m.RecordingFrequency}

	for i := range m.RecordingModeOverrides {
		o := m.RecordingModeOverrides[i]
		out.RecordingModeOverrides = append(out.RecordingModeOverrides, recordingModeOverrideJSON{
			Description:        o.Description,
			ResourceTypes:      o.ResourceTypes,
			RecordingFrequency: o.RecordingFrequency,
		})
	}

	return out
}
