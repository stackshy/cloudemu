package cloudasset

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const verbExport = "export"

// ExportAssets returns the assets of the inventory that match the request.
//
//cloudemu:operation lro
func (m *Mock) ExportAssets(ctx context.Context, req *driver.ExportRequest) (*driver.ExportResult, error) {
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
