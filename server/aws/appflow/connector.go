package appflow

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// Response keys used by more than one connector operation.
const (
	keyConnectorArn = "connectorArn"
	keyConnectors   = "connectors"
)

// provisioningBody is the connectorProvisioningConfig block of a request.
type provisioningBody struct {
	Lambda struct {
		LambdaArn string `json:"lambdaArn"`
	} `json:"lambda"`
}

func (h *Handler) registerConnector(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientToken      string           `json:"clientToken"`
		ConnectorLabel   string           `json:"connectorLabel"`
		ProvisioningType string           `json:"connectorProvisioningType"`
		Provisioning     provisioningBody `json:"connectorProvisioningConfig"`
		Description      string           `json:"description"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	arn, err := h.af.RegisterConnector(r.Context(), &driver.RegisterConnectorInput{
		ConnectorLabel:   body.ConnectorLabel,
		ProvisioningType: body.ProvisioningType,
		LambdaArn:        body.Provisioning.Lambda.LambdaArn,
		Description:      body.Description,
		ClientToken:      body.ClientToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyConnectorArn: arn})
}

func (h *Handler) updateConnectorRegistration(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectorLabel string           `json:"connectorLabel"`
		Provisioning   provisioningBody `json:"connectorProvisioningConfig"`
		Description    *string          `json:"description"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	arn, err := h.af.UpdateConnectorRegistration(r.Context(), &driver.UpdateConnectorRegistrationInput{
		ConnectorLabel: body.ConnectorLabel,
		LambdaArn:      body.Provisioning.Lambda.LambdaArn,
		Description:    body.Description,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyConnectorArn: arn})
}

func (h *Handler) unregisterConnector(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectorLabel string `json:"connectorLabel"`
		ForceDelete    bool   `json:"forceDelete"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	if err := h.af.UnregisterConnector(r.Context(), body.ConnectorLabel, body.ForceDelete); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{})
}

func (h *Handler) listConnectors(w http.ResponseWriter, r *http.Request) {
	var body pageBody
	if !decodeJSON(w, r, &body) {
		return
	}

	connectors, next, err := h.af.ListConnectors(r.Context(), driver.Page(body))
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, withNext(map[string]any{keyConnectors: connectorDetails(connectors)}, next))
}

func (h *Handler) describeConnectors(w http.ResponseWriter, r *http.Request) {
	var body struct {
		pageBody
		ConnectorTypes []string `json:"connectorTypes"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	connectors, next, err := h.af.DescribeConnectors(r.Context(), body.ConnectorTypes, driver.Page(body.pageBody))
	if err != nil {
		writeErr(w, err)

		return
	}

	configs := make(map[string]connectorWire, len(connectors))
	for i := range connectors {
		configs[connectors[i].ConnectorType] = connectorToWire(&connectors[i])
	}

	writeJSON(w, withNext(map[string]any{
		"connectorConfigurations": configs, keyConnectors: connectorDetails(connectors),
	}, next))
}

func (h *Handler) describeConnector(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectorType  string `json:"connectorType"`
		ConnectorLabel string `json:"connectorLabel"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	out, err := h.af.DescribeConnector(r.Context(), body.ConnectorType, body.ConnectorLabel)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"connectorConfiguration": connectorToWire(out)})
}

func (h *Handler) listConnectorEntities(w http.ResponseWriter, r *http.Request) {
	var body struct {
		pageBody
		ConnectorProfileName string `json:"connectorProfileName"`
		ConnectorType        string `json:"connectorType"`
		APIVersion           string `json:"apiVersion"`
		EntitiesPath         string `json:"entitiesPath"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	entities, next, err := h.af.ListConnectorEntities(r.Context(), &driver.ListConnectorEntitiesInput{
		ConnectorProfileName: body.ConnectorProfileName,
		ConnectorType:        body.ConnectorType,
		APIVersion:           body.APIVersion,
		EntitiesPath:         body.EntitiesPath,
		Page:                 driver.Page(body.pageBody),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, withNext(map[string]any{"connectorEntityMap": entities}, next))
}

func (h *Handler) describeConnectorEntity(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectorEntityName  string `json:"connectorEntityName"`
		ConnectorProfileName string `json:"connectorProfileName"`
		ConnectorType        string `json:"connectorType"`
		APIVersion           string `json:"apiVersion"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	fields, err := h.af.DescribeConnectorEntity(r.Context(), &driver.DescribeConnectorEntityInput{
		ConnectorEntityName:  body.ConnectorEntityName,
		ConnectorProfileName: body.ConnectorProfileName,
		ConnectorType:        body.ConnectorType,
		APIVersion:           body.APIVersion,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"connectorEntityFields": fields})
}

// connectorWire is a ConnectorConfiguration with its timestamp as the epoch
// seconds restJson1 uses; the outer field hides the embedded one.
type connectorWire struct {
	*driver.ConnectorConfiguration
	RegisteredAt *float64 `json:"registeredAt,omitempty"`
}

func connectorToWire(c *driver.ConnectorConfiguration) connectorWire {
	return connectorWire{ConnectorConfiguration: c, RegisteredAt: epochOrNil(c.RegisteredAt)}
}

// connectorDetail is a connector's ConnectorDetail summary.
type connectorDetail struct {
	ConnectorType             string   `json:"connectorType"`
	ConnectorLabel            string   `json:"connectorLabel,omitempty"`
	ConnectorName             string   `json:"connectorName,omitempty"`
	ConnectorDescription      string   `json:"connectorDescription,omitempty"`
	ConnectorOwner            string   `json:"connectorOwner,omitempty"`
	ConnectorVersion          string   `json:"connectorVersion,omitempty"`
	ConnectorModes            []string `json:"connectorModes,omitempty"`
	ConnectorProvisioningType string   `json:"connectorProvisioningType,omitempty"`
	RegisteredAt              *float64 `json:"registeredAt,omitempty"`
	RegisteredBy              string   `json:"registeredBy,omitempty"`
}

func connectorDetails(connectors []driver.ConnectorConfiguration) []connectorDetail {
	out := make([]connectorDetail, 0, len(connectors))

	for i := range connectors {
		c := &connectors[i]
		out = append(out, connectorDetail{
			ConnectorType: c.ConnectorType, ConnectorLabel: c.ConnectorLabel, ConnectorName: c.ConnectorName,
			ConnectorDescription: c.ConnectorDescription, ConnectorOwner: c.ConnectorOwner,
			ConnectorVersion: c.ConnectorVersion, ConnectorModes: c.ConnectorModes,
			ConnectorProvisioningType: c.ConnectorProvisioningType,
			RegisteredAt:              epochOrNil(c.RegisteredAt), RegisteredBy: c.RegisteredBy,
		})
	}

	return out
}
