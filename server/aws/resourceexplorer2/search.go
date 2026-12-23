package resourceexplorer2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type supportedResourceType struct {
	Service      string `json:"Service"`
	ResourceType string `json:"ResourceType"`
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		QueryString *string `json:"QueryString"`
		ViewArn     string  `json:"ViewArn"`
	}

	if !decode(w, r, &req) {
		return
	}

	if req.QueryString == nil {
		wire.WriteJSONError(w, http.StatusBadRequest, driver.ExValidation, "QueryString is required")
		return
	}

	out, err := h.svc.Search(r.Context(), driver.SearchInput{Page: req.page(), Query: *req.QueryString, ViewARN: req.ViewArn})
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, searchResponse{
		Resources: toResources(out.Resources), ViewArn: out.ViewARN, NextToken: out.NextToken,
		Count: &resourceCount{TotalResources: out.Total, Complete: out.Complete},
	}, nil)
}

func (h *Handler) listResources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		Filters searchFilter `json:"Filters"`
		ViewArn string       `json:"ViewArn"`
	}

	if !decode(w, r, &req) {
		return
	}

	out, err := h.svc.ListResources(r.Context(), driver.SearchInput{
		Page: req.page(), Query: req.Filters.FilterString, ViewARN: req.ViewArn,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, searchResponse{Resources: toResources(out.Resources), ViewArn: out.ViewARN, NextToken: out.NextToken}, nil)
}

func (h *Handler) listSupportedResourceTypes(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decode(w, r, &req) {
		return
	}

	types, next, err := h.svc.ListSupportedResourceTypes(r.Context(), req.page())

	body := struct {
		ResourceTypes []supportedResourceType `json:"ResourceTypes"`
		NextToken     string                  `json:"NextToken,omitempty"`
	}{make([]supportedResourceType, 0, len(types)), next}

	for _, t := range types {
		body.ResourceTypes = append(body.ResourceTypes, supportedResourceType(t))
	}

	reply(w, body, err)
}
