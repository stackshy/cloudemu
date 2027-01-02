package deployments

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	template "github.com/stackshy/cloudemu/v2/internal/armtemplate"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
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

	if apiErr := h.checkKnownTypes(p.plan); apiErr != nil {
		apiErr.write(w)
		return
	}

	// Validation registers the template's providers too, so the validated
	// deployment is not refused for a missing registration.
	h.registerProviders(h.flatten(r, p, 0))

	params := map[string]driver.Parameter{}
	for name, prm := range p.session.Parameters() {
		params[name] = driver.Parameter{Type: prm.Type, Value: prm.Value, Secure: prm.Secure}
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
func (h *Handler) exportTemplate(w http.ResponseWriter, r *http.Request, rt *route) {
	d, ok := h.stored(w, r, rt)
	if !ok {
		return
	}

	tpl, err := template.DecodeJSON(d.Template)
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Internal, azurearm.ReasonInternalServerError, "the stored template is unreadable"))
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, struct {
		Template any `json:"template"`
	}{tpl})
}

// cancel asks the store to cancel a deployment.
func (h *Handler) cancel(w http.ResponseWriter, r *http.Request, rt *route) {
	if err := h.store.CancelDeployment(r.Context(), rt.sub, rt.rg, rt.name); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// operations lists the deployment operations, or returns one by id.
func (h *Handler) operations(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.id != "" {
		d, op, err := h.store.GetDeploymentOperation(r.Context(), rt.sub, rt.rg, rt.name, rt.id)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, renderOperation(d, op))

		return
	}

	d, ok := h.stored(w, r, rt)
	if !ok {
		return
	}

	items, next := azurearm.Paginate(r, d.Operations, pageSize)
	out := page[operationBody]{Value: make([]operationBody, 0, len(items)), NextLink: next}

	for i := range items {
		out.Value = append(out.Value, renderOperation(d, &items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}
