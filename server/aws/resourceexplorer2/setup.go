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

	id, err := h.rx.CreateResourceExplorerSetup(r.Context(), driver.CreateSetupInput{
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

	id, err := h.rx.DeleteResourceExplorerSetup(r.Context(), driver.DeleteSetupInput{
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

	regions, next, err := h.rx.GetResourceExplorerSetup(r.Context(), driver.GetSetupInput{Page: req.page(), TaskID: req.TaskID})

	body := struct {
		Regions   []regionStatus `json:"Regions"`
		NextToken string         `json:"NextToken,omitempty"`
	}{make([]regionStatus, 0, len(regions)), next}

	for i := range regions {
		body.Regions = append(body.Regions, toRegionStatus(&regions[i]))
	}

	reply(w, body, err)
}
