package postgresflex

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type armConfiguration struct {
	ID         string        `json:"id,omitempty"`
	Name       string        `json:"name,omitempty"`
	Type       string        `json:"type,omitempty"`
	Properties *armConfigCfg `json:"properties,omitempty"`
}

type armConfigCfg struct {
	// An empty value is a real one, such as no azure.extensions.
	Value                  string `json:"value"`
	Source                 string `json:"source,omitempty"`
	Description            string `json:"description,omitempty"`
	DataType               string `json:"dataType,omitempty"`
	DefaultValue           string `json:"defaultValue"`
	AllowedValues          string `json:"allowedValues,omitempty"`
	DocumentationLink      string `json:"documentationLink,omitempty"`
	IsDynamicConfig        bool   `json:"isDynamicConfig"`
	IsReadOnly             bool   `json:"isReadOnly"`
	IsConfigPendingRestart bool   `json:"isConfigPendingRestart"`
}

func (h *Handler) serveConfiguration(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	cf, ok := h.configurations()
	if !ok {
		writeUnsupported(w, "configurations")
		return
	}

	if _, ok := h.lookupInScope(w, r, rp); !ok {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listConfigurations(w, r, rp, cf)

		return
	}

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		h.putConfiguration(w, r, rp, cf)
	case http.MethodGet:
		h.getConfiguration(w, r, rp, cf)
	default:
		writeMethodNotAllowed(w)
	}
}

func (*Handler) putConfiguration(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, cf rdsdriver.Configurations,
) {
	var body armConfiguration
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := rdsdriver.ConfigurationConfig{Server: rp.ResourceName, Name: rp.SubResourceName}
	if body.Properties != nil {
		cfg.Value = body.Properties.Value
	}

	out, err := cf.SetConfiguration(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAccepted(w, r, toARMConfiguration(out, rp))
}

func (*Handler) getConfiguration(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, cf rdsdriver.Configurations,
) {
	out, err := cf.GetConfiguration(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMConfiguration(out, rp))
}

//nolint:dupl // mirrors the sibling list handler by design.
func (*Handler) listConfigurations(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, cf rdsdriver.Configurations,
) {
	items, err := cf.ListConfigurations(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]armConfiguration, 0, len(items))
	for i := range items {
		out = append(out, toARMConfiguration(&items[i], rp))
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[armConfiguration]{Value: out})
}

func toARMConfiguration(c *rdsdriver.Configuration, rp *azurearm.ResourcePath) armConfiguration {
	return armConfiguration{
		ID:   childResourceID(rp, subConfigurations, c.Name),
		Name: c.Name,
		Type: providerName + "/" + resourceFlexibleServers + "/" + subConfigurations,
		Properties: &armConfigCfg{
			Value:                  c.Value,
			Source:                 c.Source,
			Description:            c.Description,
			DataType:               c.DataType,
			DefaultValue:           c.DefaultValue,
			AllowedValues:          c.AllowedValues,
			DocumentationLink:      c.DocumentationLink,
			IsDynamicConfig:        c.IsDynamicConfig,
			IsReadOnly:             c.IsReadOnly,
			IsConfigPendingRestart: c.IsConfigPendingRestart,
		},
	}
}
