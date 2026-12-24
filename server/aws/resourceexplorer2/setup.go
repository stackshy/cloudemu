package resourceexplorer2

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type taskBody struct {
	TaskID string `json:"TaskId"`
}

func (h *Handler) createSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegionList        []string `json:"RegionList"`
		AggregatorRegions []string `json:"AggregatorRegions"`
		ViewName          string   `json:"ViewName"`
	}

	if !decode(w, r, &req) {
		return
	}

	id, err := h.svc.CreateResourceExplorerSetup(r.Context(), driver.CreateSetupInput{
		Regions: req.RegionList, AggregatorRegions: req.AggregatorRegions, ViewName: req.ViewName,
	})
	reply(w, taskBody{TaskID: id}, err)
}

func (h *Handler) deleteSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegionList         []string `json:"RegionList"`
		DeleteInAllRegions bool     `json:"DeleteInAllRegions"`
	}

	if !decode(w, r, &req) {
		return
	}

	id, err := h.svc.DeleteResourceExplorerSetup(r.Context(), driver.DeleteSetupInput{
		Regions: req.RegionList, AllRegions: req.DeleteInAllRegions,
	})
	reply(w, taskBody{TaskID: id}, err)
}

func (h *Handler) getSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		taskBody
	}

	if !decode(w, r, &req) {
		return
	}

	regions, next, err := h.svc.GetResourceExplorerSetup(r.Context(), req.TaskID, req.page())

	body := struct {
		Regions   []regionStatus `json:"Regions"`
		NextToken string         `json:"NextToken,omitempty"`
	}{make([]regionStatus, 0, len(regions)), next}

	for i := range regions {
		body.Regions = append(body.Regions, toRegionStatus(&regions[i]))
	}

	reply(w, body, err)
}

func (h *Handler) getAccountConfiguration(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.svc.GetAccountLevelServiceConfiguration(r.Context())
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

	services, next, err := h.svc.ListStreamingAccessForServices(r.Context(), req.page())
	reply(w, struct {
		StreamingAccessForServices []string `json:"StreamingAccessForServices"`
		NextToken                  string   `json:"NextToken,omitempty"`
	}{nonNil(services), next}, err)
}
