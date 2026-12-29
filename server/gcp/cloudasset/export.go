package cloudasset

import (
	"cmp"
	"encoding/json"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const (
	exportRequestTypeURL  = "type.googleapis.com/google.cloud.asset.v1.ExportAssetsRequest"
	exportResponseTypeURL = "type.googleapis.com/google.cloud.asset.v1.ExportAssetsResponse"
)

// exportAssets answers with the operation of the export. It is done and has
// the asset list inline, so a caller that never polls works too.
func (h *Handler) exportAssets(w http.ResponseWriter, r *http.Request, scope string) {
	body := readJSONBody(r)
	parsed := parseFilter(strOrEmpty(body["filter"]))

	outputConfig, err := parseOutputConfig(body["outputConfig"])
	if err != nil {
		writeCErr(w, err)
		return
	}

	out, err := h.assets.ExportAssets(r.Context(), &driver.ExportRequest{
		Parent: scope,
		Filter: driver.AssetFilter{
			Services:  parsed.Query.Services,
			Type:      parsed.Query.Type,
			Types:     parsed.Query.Types,
			Region:    parsed.Query.Region,
			Labels:    parsed.Query.Tags,
			MatchNone: parsed.ForceEmpty,
		},
		OutputConfig: outputConfig,
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	op, _ := opdriver.SlotFrom(r.Context()).Operation()
	writeExportOperation(w, &op, out)
}

func parseOutputConfig(v any) (*driver.OutputConfig, error) {
	if v == nil {
		return nil, nil //nolint:nilnil // a request without a destination
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	var out driver.OutputConfig
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid outputConfig: %v", err)
	}

	return &out, nil
}

func writeExportOperation(w http.ResponseWriter, op *opdriver.Operation, out *driver.ExportResult) {
	response, err := gcprest.TypedAny(newExportResponse(out), exportResponseTypeURL)
	if err != nil {
		writeCErr(w, err)
		return
	}

	metadata := json.RawMessage(`{"@type":"` + exportRequestTypeURL + `"}`)

	writeJSON(w, http.StatusOK, gcprest.LongRunning(op, response, metadata))
}

// exportResponse is an ExportAssetsResponse. It echoes the requested
// destination and adds the asset list, which real Cloud Asset writes there.
type exportResponse struct {
	ReadTime     string               `json:"readTime"`
	Assets       []map[string]any     `json:"assets"`
	OutputConfig *driver.OutputConfig `json:"outputConfig,omitempty"`
	OutputResult map[string]any       `json:"outputResult,omitempty"`
}

func newExportResponse(out *driver.ExportResult) *exportResponse {
	assets := make([]map[string]any, 0, len(out.Assets))

	for i := range out.Assets {
		a := &out.Assets[i]
		assets = append(assets, resourceToAsset(&resourcediscovery.Resource{
			Service: a.Service, Type: a.Type, ID: a.ID, ARN: a.Path, Region: a.Region, Tags: a.Labels,
		}))
	}

	return &exportResponse{
		ReadTime:     out.ReadTime.Format(time.RFC3339Nano),
		Assets:       assets,
		OutputConfig: out.OutputConfig,
		OutputResult: exportOutputResult(out.OutputConfig),
	}
}

// exportOutputResult derives the ExportAssetsResponse.outputResult from the
// requested destination: a GCS destination reports the written object uri(s),
// a BigQuery destination the target dataset.
func exportOutputResult(c *driver.OutputConfig) map[string]any {
	if c == nil {
		return nil
	}

	if gcs := c.GCSDestination; gcs != nil {
		// A uriPrefix destination lands one object per asset type; report the
		// prefix as the written location.
		if uri := cmp.Or(gcs.URI, gcs.URIPrefix); uri != "" {
			return map[string]any{"gcsResult": map[string]any{"uriList": []string{uri}}}
		}
	}

	if bq := c.BigQueryDestination; bq != nil && bq.Dataset != "" {
		return map[string]any{"bigqueryResult": map[string]any{"dataset": bq.Dataset}}
	}

	return nil
}
