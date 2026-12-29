package aps

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// serveAnomalyDetectorCollection routes /workspaces/{id}/anomalydetectors.
func (h *Handler) serveAnomalyDetectorCollection(w http.ResponseWriter, r *http.Request, workspaceID string) {
	switch r.Method {
	case http.MethodPost:
		h.createAnomalyDetector(w, r, workspaceID)
	case http.MethodGet:
		h.listAnomalyDetectors(w, r, workspaceID)
	default:
		methodNotAllowed(w)
	}
}

// serveAnomalyDetectorItem routes /workspaces/{id}/anomalydetectors/{detectorId}.
func (h *Handler) serveAnomalyDetectorItem(w http.ResponseWriter, r *http.Request, workspaceID, detectorID string) {
	switch r.Method {
	case http.MethodGet:
		h.describeAnomalyDetector(w, r, workspaceID, detectorID)
	case http.MethodPut:
		h.putAnomalyDetector(w, r, workspaceID, detectorID)
	case http.MethodDelete:
		h.deleteAnomalyDetector(w, r, workspaceID, detectorID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createAnomalyDetector(w http.ResponseWriter, r *http.Request, workspaceID string) {
	var req detectorRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	d, err := h.aps.CreateAnomalyDetector(ctx, &driver.CreateAnomalyDetectorInput{
		AnomalyDetectorSettings: req.settings(),
		WorkspaceID:             workspaceID,
		Alias:                   req.Alias,
		ClientToken:             req.ClientToken,
		Tags:                    req.Tags,
	})
	writeDetector(w, d, err)
}

func (h *Handler) putAnomalyDetector(w http.ResponseWriter, r *http.Request, workspaceID, detectorID string) {
	var req detectorRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	d, err := h.aps.PutAnomalyDetector(ctx, &driver.PutAnomalyDetectorInput{
		AnomalyDetectorSettings: req.settings(),
		WorkspaceID:             workspaceID,
		DetectorID:              detectorID,
	})
	writeDetector(w, d, err)
}

// writeDetector answers a create or put.
func writeDetector(w http.ResponseWriter, d *driver.AnomalyDetector, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, detectorResultJSON{
		AnomalyDetectorID: d.DetectorID, Arn: d.Arn, Status: statusJSON{StatusCode: d.Status}, Tags: d.Tags,
	})
}

func (h *Handler) describeAnomalyDetector(w http.ResponseWriter, r *http.Request, workspaceID, detectorID string) {
	d, err := h.aps.DescribeAnomalyDetector(r.Context(), workspaceID, detectorID)
	if err != nil {
		writeErr(w, err)

		return
	}

	f := &d.Configuration

	writeJSON(w, http.StatusOK, map[string]detectorJSON{"anomalyDetector": {
		detectorSummaryJSON:         detectorSummary(d),
		EvaluationIntervalInSeconds: d.EvaluationIntervalInSeconds,
		MissingDataAction:           (*missingDataJSON)(d.MissingDataAction),
		Configuration: detectorConfigurationJSON{RandomCutForest: &randomCutForestJSON{
			Query:                       f.Query,
			ShingleSize:                 f.ShingleSize,
			SampleSize:                  f.SampleSize,
			IgnoreNearExpectedFromAbove: (*ignoreNearExpectedJSON)(f.IgnoreNearExpectedFromAbove),
			IgnoreNearExpectedFromBelow: (*ignoreNearExpectedJSON)(f.IgnoreNearExpectedFromBelow),
		}},
		Labels: d.Labels,
	}})
}

func (h *Handler) deleteAnomalyDetector(w http.ResponseWriter, r *http.Request, workspaceID, detectorID string) {
	if err := h.aps.DeleteAnomalyDetector(r.Context(), workspaceID, detectorID); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) listAnomalyDetectors(w http.ResponseWriter, r *http.Request, workspaceID string) {
	q := r.URL.Query()

	page, ok := decodePage(w, q)
	if !ok {
		return
	}

	detectors, next, err := h.aps.ListAnomalyDetectors(r.Context(), workspaceID, q.Get("alias"), page)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, detectorListJSON{
		AnomalyDetectors: mapSlice(detectors, detectorSummary), NextToken: next,
	})
}

func detectorSummary(d *driver.AnomalyDetector) detectorSummaryJSON {
	return detectorSummaryJSON{
		Arn:               d.Arn,
		AnomalyDetectorID: d.DetectorID,
		Alias:             d.Alias,
		Status:            statusJSON{StatusCode: d.Status},
		CreatedAt:         epochOrNil(d.CreatedAt),
		ModifiedAt:        epochOrNil(d.ModifiedAt),
		Tags:              d.Tags,
	}
}

func (req *detectorRequest) settings() driver.AnomalyDetectorSettings {
	out := driver.AnomalyDetectorSettings{
		EvaluationIntervalInSeconds: req.EvaluationIntervalInSeconds,
		MissingDataAction:           (*driver.MissingDataAction)(req.MissingDataAction),
		Labels:                      req.Labels,
	}

	if f := req.Configuration.RandomCutForest; f != nil {
		out.Configuration = &driver.RandomCutForest{
			Query:                       f.Query,
			ShingleSize:                 f.ShingleSize,
			SampleSize:                  f.SampleSize,
			IgnoreNearExpectedFromAbove: (*driver.IgnoreNearExpected)(f.IgnoreNearExpectedFromAbove),
			IgnoreNearExpectedFromBelow: (*driver.IgnoreNearExpected)(f.IgnoreNearExpectedFromBelow),
		}
	}

	return out
}
