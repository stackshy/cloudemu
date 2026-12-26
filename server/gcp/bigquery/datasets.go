package bigquery

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// insertDataset handles POST /datasets.
func (h *Handler) insertDataset(w http.ResponseWriter, r *http.Request, rt route) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}

	var wd wireDataset
	if !decodeJSON(w, body, &wd) {
		return
	}

	ds := datasetFromWire(&wd)
	if wd.DatasetReference != nil && wd.DatasetReference.DatasetID != "" {
		ds.DatasetID = wd.DatasetReference.DatasetID
	}

	created, err := h.bq.InsertDataset(r.Context(), rt.project, ds)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, datasetToWire(reqHost(r), created))
}

// getDataset handles GET /datasets/{d}.
func (h *Handler) getDataset(w http.ResponseWriter, r *http.Request, rt route) {
	ds, err := h.bq.GetDataset(r.Context(), rt.project, rt.dataset)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if out, ok := datasetInView(w, reqHost(r), r.URL.Query().Get("datasetView"), ds); ok {
		gcprest.WriteJSON(w, http.StatusOK, out)
	}
}

// listDatasets handles GET /datasets.
func (h *Handler) listDatasets(w http.ResponseWriter, r *http.Request, rt route) {
	datasets, err := h.bq.ListDatasets(r.Context(), rt.project)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	q := r.URL.Query()

	datasets, ok := selectDatasets(w, q, datasets)
	if !ok {
		return
	}

	page, next, ok := listPage(w, q, datasets, func(ds *driver.Dataset) string { return ds.DatasetID })
	if !ok {
		return
	}

	items := make([]datasetListEntry, 0, len(page))

	for _, ds := range page {
		items = append(items, datasetListEntry{
			Kind:             kindDataset,
			ID:               datasetIDStr(ds.ProjectID, ds.DatasetID),
			DatasetReference: &wireDatasetRef{ProjectID: ds.ProjectID, DatasetID: ds.DatasetID},
			FriendlyName:     ds.FriendlyName,
			Labels:           ds.Labels,
			Location:         ds.Location,
		})
	}

	gcprest.WriteJSON(w, http.StatusOK, datasetList{
		Kind:          kindDatasetList,
		Etag:          "cloudemu",
		NextPageToken: next,
		Datasets:      items,
	})
}

// patchDataset handles PATCH (replace=false, merge) and PUT (replace=true).
func (h *Handler) patchDataset(w http.ResponseWriter, r *http.Request, rt route, replace bool) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}

	patch, ok := datasetPatchFromBody(w, body)
	if !ok {
		return
	}

	patch.IfMatch = ifMatch(r)

	var (
		ds  *driver.Dataset
		err error
	)

	if replace {
		ds, err = h.bq.UpdateDataset(r.Context(), rt.project, rt.dataset, patch)
	} else {
		ds, err = h.bq.PatchDataset(r.Context(), rt.project, rt.dataset, patch)
	}

	if err != nil {
		writeUpdateErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, datasetToWire(reqHost(r), ds))
}

// deleteDataset handles DELETE /datasets/{d}. deleteContents=true removes a
// non-empty dataset with its tables.
func (h *Handler) deleteDataset(w http.ResponseWriter, r *http.Request, rt route) {
	deleteContents := r.URL.Query().Get("deleteContents") == "true"

	if err := h.bq.DeleteDataset(r.Context(), rt.project, rt.dataset, deleteContents); err != nil {
		// BigQuery answers a dataset that still holds tables with HTTP 400
		// resourceInUse, not with the 409 other GCP services use.
		if cerrors.IsFailedPrecondition(err) {
			gcprest.WriteError(w, http.StatusBadRequest, "resourceInUse", cerrors.Message(err))
			return
		}

		gcprest.WriteCErr(w, err)

		return
	}

	h.iam.Delete(datasetResource(rt))

	w.WriteHeader(http.StatusNoContent)
}

// datasetFromWire converts an insert body to a driver dataset.
func datasetFromWire(wd *wireDataset) *driver.Dataset {
	ds := &driver.Dataset{
		FriendlyName: wd.FriendlyName,
		Description:  wd.Description,
		Location:     wd.Location,
		Labels:       wd.Labels,
		Access:       accessFromWire(wd.Access),
	}

	if wd.DatasetReference != nil {
		ds.ProjectID = wd.DatasetReference.ProjectID
		ds.DatasetID = wd.DatasetReference.DatasetID
	}

	ds.DefaultTableExpirationMs = int64(wd.DefaultTableExpirationMs)

	return ds
}
