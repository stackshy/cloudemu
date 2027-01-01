package ucstorage

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type volumeView struct {
	CatalogName     string `json:"catalog_name"`
	SchemaName      string `json:"schema_name"`
	Name            string `json:"name"`
	FullName        string `json:"full_name"`
	VolumeID        string `json:"volume_id"`
	VolumeType      string `json:"volume_type"`
	Comment         string `json:"comment,omitempty"`
	StorageLocation string `json:"storage_location,omitempty"`
	MetastoreID     string `json:"metastore_id"`
	databricks.AuditView
}

type createVolumeRequest struct {
	Name            string `json:"name"`
	CatalogName     string `json:"catalog_name"`
	SchemaName      string `json:"schema_name"`
	VolumeType      string `json:"volume_type"`
	StorageLocation string `json:"storage_location"`
	Comment         string `json:"comment"`
}

type updateVolumeRequest struct {
	NewName *string `json:"new_name"`
	Comment *string `json:"comment"`
	Owner   *string `json:"owner"`
}

type listVolumesResponse struct {
	Volumes []volumeView `json:"volumes"`
}

func viewVolume(v *driver.Volume) volumeView {
	return volumeView{
		CatalogName:     v.CatalogName,
		SchemaName:      v.SchemaName,
		Name:            v.Name,
		FullName:        v.FullName(),
		VolumeID:        v.ID,
		VolumeType:      v.VolumeType,
		Comment:         v.Comment,
		StorageLocation: v.StorageLocation,
		MetastoreID:     v.MetastoreID,
		AuditView:       databricks.AuditView(v.Audit),
	}
}

func (h *Handler) serveVolumes(w http.ResponseWriter, r *http.Request, item string) {
	if item == "" {
		h.serveVolumeCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		v, err := h.dp.GetVolume(ctx, scope.DataPlaneID(ctx), item)
		databricks.Reply(w, v, err, viewVolume)
	case http.MethodPatch:
		var in updateVolumeRequest
		if !decode(w, r, &in) {
			return
		}

		v, err := h.dp.UpdateVolume(ctx, scope.DataPlaneID(ctx), item, driver.VolumeUpdate(in))
		databricks.Reply(w, v, err, viewVolume)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteVolume(ctx, scope.DataPlaneID(ctx), item))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveVolumeCollection(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()

	switch r.Method {
	case http.MethodPost:
		var in createVolumeRequest
		if !decode(w, r, &in) {
			return
		}

		v, err := h.dp.CreateVolume(ctx, scope.DataPlaneID(ctx), driver.VolumeConfig(in))
		databricks.Reply(w, v, err, viewVolume)
	case http.MethodGet:
		list, err := h.dp.ListVolumes(ctx, scope.DataPlaneID(ctx), q.Get("catalog_name"), q.Get("schema_name"))
		databricks.Reply(w, list, err, func(in []driver.Volume) listVolumesResponse {
			return listVolumesResponse{Volumes: databricks.Views(in, viewVolume)}
		})
	default:
		methodNotAllowed(w)
	}
}
