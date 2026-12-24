package deployments

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	"github.com/stackshy/cloudemu/v2/server/azure/deployments/template"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// validate checks a deployment without creating anything: the request, the
// template, its parameters, variables and expressions, and the dependency
// order. A failure answers 400 with the validation error, which is what real
// ARM returns.
func (h *Handler) validate(w http.ResponseWriter, r *http.Request, rt *route) {
	req, ok := decode(w, r)
	if !ok {
		return
	}

	p, apiErr := h.prepare(r, rt, req)
	if apiErr != nil {
		apiErr.write(w)
		return
	}

	// Validation registers the template's providers too, so the validated
	// deployment is not refused for a missing registration.
	h.registerProviders(h.flatten(r, p, 0))

	params := map[string]armdeployments.Parameter{}
	for name, prm := range p.session.Parameters() {
		params[name] = armdeployments.Parameter{Type: prm.Type, Value: prm.Value, Secure: prm.Secure}
	}

	validated := make([]idBody, 0, len(p.plan))
	for _, res := range p.plan {
		validated = append(validated, idBody{ID: res.ID})
	}

	azurearm.WriteJSON(w, http.StatusOK, resourceBody{
		ID:       rt.base("resourceGroups"),
		Name:     rt.name,
		Location: p.location,
		Type:     deploymentType,
		Properties: propertiesBody{
			TemplateHash:       p.template.Hash(),
			Parameters:         renderParameters(params),
			Mode:               p.req.Properties.Mode,
			ProvisioningState:  stateSucceeded,
			CorrelationID:      newGUID(),
			ValidatedResources: validated,
		},
	})
}

// exportTemplate returns the template a deployment was created from.
func (h *Handler) exportTemplate(w http.ResponseWriter, _ *http.Request, rt *route) {
	d, ok := h.store.Get(rt.sub, rt.rg, rt.name)
	if !ok {
		notFound(w, rt)
		return
	}

	tpl, err := template.DecodeJSON(d.Template)
	if err != nil {
		azurearm.WriteError(w, http.StatusInternalServerError, "InternalServerError", "the stored template is unreadable")
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, struct {
		Template any `json:"template"`
	}{tpl})
}

// cancel refuses to cancel a deployment: deployments here finish inside the
// PUT, so every stored deployment is already in a terminal state, which real
// ARM will not cancel.
func (h *Handler) cancel(w http.ResponseWriter, _ *http.Request, rt *route) {
	d, ok := h.store.Get(rt.sub, rt.rg, rt.name)
	if !ok {
		notFound(w, rt)
		return
	}

	azurearm.WriteError(w, http.StatusConflict, "DeploymentCannotBeCancelled",
		"The deployment '"+rt.name+"' cannot be canceled because it is in the terminal state '"+d.ProvisioningState+"'.")
}

// operations lists the deployment operations, or returns one by id.
func (h *Handler) operations(w http.ResponseWriter, r *http.Request, rt *route) {
	d, ok := h.store.Get(rt.sub, rt.rg, rt.name)
	if !ok {
		notFound(w, rt)
		return
	}

	if rt.id != "" {
		for i := range d.Operations {
			if strings.EqualFold(d.Operations[i].OperationID, rt.id) {
				azurearm.WriteJSON(w, http.StatusOK, renderOperation(&d, &d.Operations[i]))
				return
			}
		}

		azurearm.WriteError(w, http.StatusNotFound, "DeploymentOperationNotFound",
			"The deployment operation '"+rt.id+"' could not be found.")

		return
	}

	items, next := azurearm.Paginate(r, d.Operations, pageSize)
	out := page[operationBody]{Value: make([]operationBody, 0, len(items)), NextLink: next}

	for i := range items {
		out.Value = append(out.Value, renderOperation(&d, &items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// statusBody is the Azure-AsyncOperation poll response.
type statusBody struct {
	Status string     `json:"status"`
	Error  *errorBody `json:"error,omitempty"`
}

// operationStatus answers the Azure-AsyncOperation poll. A deployment runs to
// completion inside its PUT, so the status is always terminal; a delete
// operation (id "del-...") reports Succeeded whether or not the record is gone.
func (h *Handler) operationStatus(w http.ResponseWriter, _ *http.Request, rt *route) {
	if strings.HasPrefix(rt.id, "del-") {
		azurearm.WriteJSON(w, http.StatusOK, statusBody{Status: stateSucceeded})
		return
	}

	d, ok := h.store.Get(rt.sub, rt.rg, rt.name)
	if !ok {
		notFound(w, rt)
		return
	}

	out := statusBody{Status: d.ProvisioningState}
	if d.ErrorCode != "" {
		out.Error = &errorBody{Code: d.ErrorCode, Message: d.ErrorMessage, Details: renderDetails(d.ErrorDetails)}
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
