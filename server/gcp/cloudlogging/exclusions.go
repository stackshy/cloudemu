package cloudlogging

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// exclusionJSON is the Cloud Logging LogExclusion resource.
type exclusionJSON struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Filter      string `json:"filter,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	CreateTime  string `json:"createTime,omitempty"`
	UpdateTime  string `json:"updateTime,omitempty"`
}

func (b *exclusionJSON) toDriver() *logdriver.LogExclusion {
	return &logdriver.LogExclusion{Name: b.Name, Description: b.Description, Filter: b.Filter, Disabled: b.Disabled}
}

func toExclusionJSON(e *logdriver.LogExclusion) exclusionJSON {
	return exclusionJSON{
		Name: e.Name, Description: e.Description, Filter: e.Filter, Disabled: e.Disabled,
		CreateTime: formatTime(e.CreatedAt), UpdateTime: formatTime(e.UpdatedAt),
	}
}

func serveExclusions(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	crud{
		list: func() {
			list, err := gcp.ListExclusions(r.Context(), rt.parent)
			respondList(w, r, "exclusions", list, err, toExclusionJSON)
		},
		create: func() {
			var body exclusionJSON
			if gcprest.DecodeJSON(w, r, &body) {
				e, err := gcp.CreateExclusion(r.Context(), rt.parent, body.toDriver())
				respond(w, e, err, toExclusionJSON)
			}
		},
		get: func() {
			e, err := gcp.GetExclusion(r.Context(), rt.parent, rt.id)
			respond(w, e, err, toExclusionJSON)
		},
		patch:  func() { updateExclusion(w, r, gcp, rt) },
		remove: func() { respondEmpty(w, gcp.DeleteExclusion(r.Context(), rt.parent, rt.id)) },
	}.serve(w, r, rt.id)
}

func updateExclusion(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	var body exclusionJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	mask := r.URL.Query().Get("updateMask")

	e, err := gcp.UpdateExclusion(r.Context(), rt.parent, rt.id, &logdriver.ExclusionUpdate{
		Description: body.Description, SetDescription: maskHas(mask, "description"),
		Filter: body.Filter, SetFilter: maskHas(mask, "filter"),
		Disabled: body.Disabled, SetDisabled: maskHas(mask, "disabled"),
	})
	respond(w, e, err, toExclusionJSON)
}
