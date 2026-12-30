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

	v, err := h.rx.CreateView(r.Context(), driver.ViewInput{
		Name: req.ViewName, QueryString: req.Filters.FilterString, Included: propertyNames(req.IncludedProperties), Tags: req.Tags,
		Options: &driver.ViewOptions{ClientToken: req.ClientToken, Scope: req.Scope},
	})
	reply(w, viewResponse{View: toView(v)}, err)
}

func (h *Handler) getView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if !decode(w, r, &req) {
		return
	}

	v, err := h.rx.GetView(r.Context(), req.ViewArn)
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

	views, failed, err := h.rx.BatchGetView(r.Context(), req.ViewArns)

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

	arns, next, err := h.viewsPage(r.Context(), req.page())
	reply(w, viewList{Views: nonNil(arns), NextToken: next}, err)
}

func (h *Handler) updateView(w http.ResponseWriter, r *http.Request) {
	var req updateViewRequest
	if !decode(w, r, &req) {
		return
	}

	var in driver.ViewUpdate
	if req.Filters != nil {
		in.QueryString = &req.Filters.FilterString
	}

	if req.IncludedProperties != nil {
		names := propertyNames(*req.IncludedProperties)
		in.Included = &names
	}

	v, err := h.rx.UpdateView(r.Context(), req.ViewArn, in)
	reply(w, viewResponse{View: toView(v)}, err)
}

func (h *Handler) deleteView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if decode(w, r, &req) {
		reply(w, req, h.rx.DeleteView(r.Context(), req.ViewArn))
	}
}

func (h *Handler) associateDefaultView(w http.ResponseWriter, r *http.Request) {
	var req viewArnRequest
	if decode(w, r, &req) {
		reply(w, req, h.rx.AssociateDefaultView(r.Context(), req.ViewArn))
	}
}

func (h *Handler) disassociateDefaultView(w http.ResponseWriter, r *http.Request) {
	reply(w, struct{}{}, h.rx.DisassociateDefaultView(r.Context()))
}

func (h *Handler) getDefaultView(w http.ResponseWriter, r *http.Request) {
	arn, err := h.rx.GetDefaultView(r.Context())
	reply(w, viewArnRequest{ViewArn: arn}, err)
}
