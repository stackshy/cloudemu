package resourceexplorer2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

func (h *Handler) getAccountConfiguration(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.rx.GetAccountLevelServiceConfiguration(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	org := map[string]string{"AWSServiceAccessStatus": cfg.AWSServiceAccessStatus}
	if cfg.ServiceLinkedRole != "" {
		org["ServiceLinkedRole"] = cfg.ServiceLinkedRole
	}

	reply(w, map[string]any{"OrgConfiguration": org}, nil)
}

func (h *Handler) listStreamingAccess(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decode(w, r, &req) {
		return
	}

	services, next, err := h.rx.ListStreamingAccessForServices(r.Context(), req.page())
	reply(w, struct {
		StreamingAccessForServices []string `json:"StreamingAccessForServices"`
		NextToken                  string   `json:"NextToken,omitempty"`
	}{nonNil(services), next}, err)
}

func (h *Handler) getServiceIndex(w http.ResponseWriter, r *http.Request) {
	idx, err := h.rx.GetServiceIndex(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	reply(w, map[string]string{"Arn": idx.ARN, "Type": idx.Type}, nil)
}

func (h *Handler) listServiceIndexes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		Regions []string `json:"Regions"`
	}

	if !decode(w, r, &req) {
		return
	}

	list, next, err := h.rx.ListServiceIndexes(r.Context(), driver.ListServiceIndexesInput{Page: req.page(), Regions: req.Regions})
	reply(w, toIndexList(list, next), err)
}

// getServiceView and getManagedView have no success path: no emulated service
// creates such views.
func (h *Handler) getServiceView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServiceViewArn string `json:"ServiceViewArn"`
	}

	if decode(w, r, &req) {
		_, err := h.rx.GetServiceView(r.Context(), req.ServiceViewArn)
		reply(w, struct{}{}, err)
	}
}

func (h *Handler) getManagedView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ManagedViewArn string `json:"ManagedViewArn"`
	}

	if decode(w, r, &req) {
		_, err := h.rx.GetManagedView(r.Context(), req.ManagedViewArn)
		reply(w, struct{}{}, err)
	}
}

func (h *Handler) listServiceViews(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decode(w, r, &req) {
		return
	}

	arns, next, err := h.rx.ListServiceViews(r.Context(), req.page())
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

	arns, next, err := h.rx.ListManagedViews(r.Context(), driver.ListManagedViewsInput{
		Page: req.page(), ServicePrincipal: req.ServicePrincipal,
	})
	reply(w, struct {
		ManagedViews []string `json:"ManagedViews"`
		NextToken    string   `json:"NextToken,omitempty"`
	}{nonNil(arns), next}, err)
}
