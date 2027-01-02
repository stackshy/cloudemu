package cloudasset

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const verbExport = "export"

// checkDestination refuses an export that does not name where to write, which
// Cloud Asset requires.
// https://cloud.google.com/asset-inventory/docs/reference/rest/v1/TopLevel/exportAssets
func checkDestination(c *driver.OutputConfig) error {
	switch {
	case c == nil:
		return gcperr.Invalid("output_config is required")
	case c.GCSDestination != nil:
		if c.GCSDestination.URI == "" && c.GCSDestination.URIPrefix == "" {
			return gcperr.Invalid("output_config.gcs_destination needs uri or uri_prefix")
		}
	case c.BigQueryDestination != nil:
		if c.BigQueryDestination.Dataset == "" || c.BigQueryDestination.Table == "" {
			return gcperr.Invalid("output_config.bigquery_destination needs dataset and table")
		}
	default:
		return gcperr.Invalid("output_config needs gcs_destination or bigquery_destination")
	}

	return nil
}

// ExportAssets returns the assets of the inventory that match the request.
//
//cloudemu:operation lro
func (m *Mock) ExportAssets(ctx context.Context, req *driver.ExportRequest) (*driver.ExportResult, error) {
	if err := checkDestination(req.OutputConfig); err != nil {
		return nil, err
	}

	out := &driver.ExportResult{ReadTime: m.opts.Clock.Now().UTC(), OutputConfig: req.OutputConfig, Assets: []driver.Asset{}}

	if m.inventory == nil || req.Filter.MatchNone {
		return out, nil
	}

	found, err := m.inventory.List(ctx, resourcediscovery.Query{
		Services: req.Filter.Services,
		Type:     req.Filter.Type,
		Types:    req.Filter.Types,
		Region:   req.Filter.Region,
		Tags:     req.Filter.Labels,
	})
	if err != nil {
		return nil, err
	}

	for i := range found {
		r := &found[i]
		out.Assets = append(out.Assets, driver.Asset{
			Service: r.Service, Type: r.Type, ID: r.ID, Path: r.ARN, Region: r.Region,
			Labels: resourcediscovery.StripInternalTags(r.Tags),
		})
	}

	return out, nil
}

func (m *Mock) exportAssetsOperation(_ context.Context, req *driver.ExportRequest, out *driver.ExportResult) (opdriver.Start, bool) {
	raw, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := cmp.Or(req.Parent, "projects/"+m.opts.ProjectID)

	return opdriver.Start{
		Name:    parent + "/operations/" + driver.ExportOperationPrefix + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.OperationService,
		Parent:  parent,
		Type:    verbExport,
		Target:  parent,
		Result:  raw,
	}, true
}
