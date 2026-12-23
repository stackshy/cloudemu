package resourceexplorer2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type viewResponse struct {
	View *viewWire `json:"View"`
}

func (h *Handler) createView(w http.ResponseWriter, r *http.Request) {
	var req createViewRequest
	if !decode(w, r, &req) {
		return
	}

	v, err := h.svc.CreateView(r.Context(), driver.CreateViewInput{
		Name: req.ViewName, ClientToken: req.ClientToken, Scope: req.Scope,
		FilterString:       req.Filters.FilterString,
		IncludedProperties: propertyNames(req.IncludedProperties),
		Tags:               req.Tags,
	})
	reply(w, viewResponse{View: toView(v)}, err)
}

func (h *Handler) getView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if !decode(w, r, &req) {
		return
	}

	v, err := h.svc.GetView(r.Context(), req.ViewArn)
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, struct {
		viewResponse
		tagsBody
	}{viewResponse{View: toView(v)}, tagsBody{Tags: nonNilTags(v.Tags)}}, nil)
}

func (h *Handler) batchGetView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArns []string `json:"ViewArns"`
	}

	if !decode(w, r, &req) {
		return
	}

	views, failed, err := h.svc.BatchGetView(r.Context(), req.ViewArns)

	body := struct {
		Views  []*viewWire `json:"Views"`
		Errors []viewError `json:"Errors"`
	}{make([]*viewWire, 0, len(views)), make([]viewError, 0, len(failed))}

	for i := range views {
		body.Views = append(body.Views, toView(&views[i]))
	}

	for _, f := range failed {
		body.Errors = append(body.Errors, viewError{ViewArn: f.ViewARN, ErrorMessage: f.Message})
	}

	reply(w, body, err)
}

func (h *Handler) listViews(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decode(w, r, &req) {
		return
	}

	arns, next, err := h.svc.ListViews(r.Context(), req.page())
	reply(w, viewList{Views: nonNil(arns), NextToken: next}, err)
}

func (h *Handler) updateView(w http.ResponseWriter, r *http.Request) {
	var req updateViewRequest
	if !decode(w, r, &req) {
		return
	}

	in := driver.UpdateViewInput{ARN: req.ViewArn}
	if req.Filters != nil {
		in.FilterString = &req.Filters.FilterString
	}

	if req.IncludedProperties != nil {
		names := propertyNames(*req.IncludedProperties)
		in.IncludedProperties = &names
	}

	v, err := h.svc.UpdateView(r.Context(), in)
	reply(w, viewResponse{View: toView(v)}, err)
}

func (h *Handler) deleteView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if decode(w, r, &req) {
		reply(w, req, h.svc.DeleteView(r.Context(), req.ViewArn))
	}
}

func (h *Handler) associateDefaultView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if decode(w, r, &req) {
		reply(w, req, h.svc.AssociateDefaultView(r.Context(), req.ViewArn))
	}
}

func (h *Handler) disassociateDefaultView(w http.ResponseWriter, r *http.Request) {
	reply(w, struct{}{}, h.svc.DisassociateDefaultView(r.Context()))
}

func (h *Handler) getDefaultView(w http.ResponseWriter, r *http.Request) {
	arn, err := h.svc.GetDefaultView(r.Context())
	reply(w, viewArnRequest{ViewArn: arn}, err)
}

// getServiceView and getManagedView have no success path: no emulated service
// creates such views.
func (h *Handler) getServiceView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServiceViewArn string `json:"ServiceViewArn"`
	}

	if decode(w, r, &req) {
		_, err := h.svc.GetServiceView(r.Context(), req.ServiceViewArn)
		reply(w, struct{}{}, err)
	}
}

func (h *Handler) getManagedView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ManagedViewArn string `json:"ManagedViewArn"`
	}

	if decode(w, r, &req) {
		_, err := h.svc.GetManagedView(r.Context(), req.ManagedViewArn)
		reply(w, struct{}{}, err)
	}
}

func (h *Handler) listServiceViews(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decode(w, r, &req) {
		return
	}

	arns, next, err := h.svc.ListServiceViews(r.Context(), req.page())
	reply(w, struct {
		ServiceViews []string `json:"ServiceViews"`
		NextToken    string   `json:"NextToken,omitempty"`
	}{nonNil(arns), next}, err)
}

func (h *Handler) listManagedViews(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		ServicePrincipal *string `json:"ServicePrincipal"`
	}

	if !decode(w, r, &req) {
		return
	}

	arns, next, err := h.svc.ListManagedViews(r.Context(), req.ServicePrincipal, req.page())
	reply(w, struct {
		ManagedViews []string `json:"ManagedViews"`
		NextToken    string   `json:"NextToken,omitempty"`
	}{nonNil(arns), next}, err)
}
