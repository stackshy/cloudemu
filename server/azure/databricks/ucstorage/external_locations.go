package ucstorage

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type externalLocationView struct {
	Name             string `json:"name"`
	URL              string `json:"url"`
	CredentialName   string `json:"credential_name"`
	CredentialID     string `json:"credential_id"`
	Comment          string `json:"comment,omitempty"`
	ReadOnly         bool   `json:"read_only"`
	Fallback         bool   `json:"fallback"`
	EnableFileEvents bool   `json:"enable_file_events"`
	MetastoreID      string `json:"metastore_id"`
	IsolationMode    string `json:"isolation_mode"`
	databricks.AuditView
}

type createExternalLocationRequest struct {
	Name             string `json:"name"`
	URL              string `json:"url"`
	CredentialName   string `json:"credential_name"`
	Comment          string `json:"comment"`
	ReadOnly         bool   `json:"read_only"`
	Fallback         bool   `json:"fallback"`
	EnableFileEvents bool   `json:"enable_file_events"`
}

type updateExternalLocationRequest struct {
	NewName          *string `json:"new_name"`
	URL              *string `json:"url"`
	CredentialName   *string `json:"credential_name"`
	Comment          *string `json:"comment"`
	Owner            *string `json:"owner"`
	IsolationMode    *string `json:"isolation_mode"`
	ReadOnly         *bool   `json:"read_only"`
	Fallback         *bool   `json:"fallback"`
	EnableFileEvents *bool   `json:"enable_file_events"`
}

type listExternalLocationsResponse struct {
	ExternalLocations []externalLocationView `json:"external_locations"`
}

func viewExternalLocation(l *driver.ExternalLocation) externalLocationView {
	return externalLocationView{
		Name:             l.Name,
		URL:              l.URL,
		CredentialName:   l.CredentialName,
		CredentialID:     l.CredentialID,
		Comment:          l.Comment,
		ReadOnly:         l.ReadOnly,
		Fallback:         l.Fallback,
		EnableFileEvents: l.EnableFileEvents,
		MetastoreID:      l.MetastoreID,
		IsolationMode:    l.IsolationMode,
		AuditView:        databricks.AuditView(l.Audit),
	}
}

func (h *Handler) serveExternalLocations(w http.ResponseWriter, r *http.Request, item string) {
	if item == "" {
		h.serveExternalLocationCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		l, err := h.dp.GetExternalLocation(ctx, scope.DataPlaneID(ctx), item)
		databricks.Reply(w, l, err, viewExternalLocation)
	case http.MethodPatch:
		var in updateExternalLocationRequest
		if !decode(w, r, &in) {
			return
		}

		l, err := h.dp.UpdateExternalLocation(ctx, scope.DataPlaneID(ctx), item, driver.ExternalLocationUpdate(in))
		databricks.Reply(w, l, err, viewExternalLocation)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteExternalLocation(ctx, scope.DataPlaneID(ctx), item))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveExternalLocationCollection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		var in createExternalLocationRequest
		if !decode(w, r, &in) {
			return
		}

		l, err := h.dp.CreateExternalLocation(ctx, scope.DataPlaneID(ctx), driver.ExternalLocationConfig(in))
		databricks.Reply(w, l, err, viewExternalLocation)
	case http.MethodGet:
		list, err := h.dp.ListExternalLocations(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.ExternalLocation) listExternalLocationsResponse {
			return listExternalLocationsResponse{ExternalLocations: databricks.Views(in, viewExternalLocation)}
		})
	default:
		methodNotAllowed(w)
	}
}
