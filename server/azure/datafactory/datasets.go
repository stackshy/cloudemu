//nolint:dupl // same child CRUD shape as the other child resources, distinct driver calls.
package datafactory

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const datasetResourceType = "Microsoft.DataFactory/factories/datasets"

func (h *Handler) serveDatasets(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	ops := h.datasetOps()
	h.serveSubResourceOps(w, r, rp, &ops)
}

//nolint:dupl // distinct driver calls for dataset and linked service CRUD.
func (h *Handler) datasetOps() subResourceOps {
	return subResourceOps{
		put: func(ctx context.Context, rp *azurearm.ResourcePath, ifMatch string, props map[string]any) (subResourceJSON, error) {
			stored, err := h.df.CreateOrUpdateDataset(ctx, dfdriver.DatasetConfig{
				Subscription:  rp.Subscription,
				ResourceGroup: rp.ResourceGroup,
				FactoryName:   rp.ResourceName,
				Name:          rp.SubResourceName,
				IfMatch:       ifMatch,
				Properties:    props,
			})
			if err != nil {
				return subResourceJSON{}, err
			}

			return toDatasetJSON(stored), nil
		},
		get: func(ctx context.Context, rp *azurearm.ResourcePath, ifNoneMatch string) (subResourceJSON, bool, error) {
			stored, notModified, err := h.df.GetDataset(
				ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, ifNoneMatch,
			)
			if err != nil {
				return subResourceJSON{}, false, err
			}

			return toDatasetJSON(stored), notModified, nil
		},
		del: func(ctx context.Context, rp *azurearm.ResourcePath) (bool, error) {
			return h.df.DeleteDataset(ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		},
		list: func(ctx context.Context, rp *azurearm.ResourcePath) ([]subResourceJSON, error) {
			stored, err := h.df.ListDatasetsByFactory(ctx, rp.ResourceGroup, rp.ResourceName)
			if err != nil {
				return nil, err
			}

			out := make([]subResourceJSON, 0, len(stored))
			for i := range stored {
				out = append(out, toDatasetJSON(&stored[i]))
			}

			return out, nil
		},
	}
}

func toDatasetJSON(ds *dfdriver.Dataset) subResourceJSON {
	return subResourceJSON{
		ID:         ds.ID,
		Name:       ds.Name,
		Type:       datasetResourceType,
		ETag:       ds.ETag,
		Properties: ds.Properties,
	}
}
