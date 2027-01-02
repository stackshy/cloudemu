//nolint:dupl // same child CRUD shape as the other child resources, distinct driver calls.
package datafactory

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const pipelineResourceType = "Microsoft.DataFactory/factories/pipelines"

func (h *Handler) servePipelines(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	ops := h.pipelineOps()
	h.serveSubResourceOps(w, r, rp, &ops)
}

//nolint:dupl // distinct driver calls for pipeline, dataset and linked service CRUD.
func (h *Handler) pipelineOps() subResourceOps {
	return subResourceOps{
		put: func(ctx context.Context, rp *azurearm.ResourcePath, ifMatch string, props map[string]any) (subResourceJSON, error) {
			stored, err := h.df.CreateOrUpdatePipeline(ctx, dfdriver.PipelineConfig{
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

			return toPipelineJSON(stored), nil
		},
		get: func(ctx context.Context, rp *azurearm.ResourcePath, ifNoneMatch string) (subResourceJSON, bool, error) {
			stored, notModified, err := h.df.GetPipeline(
				ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, ifNoneMatch,
			)
			if err != nil {
				return subResourceJSON{}, false, err
			}

			return toPipelineJSON(stored), notModified, nil
		},
		del: func(ctx context.Context, rp *azurearm.ResourcePath) (bool, error) {
			return h.df.DeletePipeline(ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		},
		list: func(ctx context.Context, rp *azurearm.ResourcePath) ([]subResourceJSON, error) {
			stored, err := h.df.ListPipelinesByFactory(ctx, rp.ResourceGroup, rp.ResourceName)
			if err != nil {
				return nil, err
			}

			out := make([]subResourceJSON, 0, len(stored))
			for i := range stored {
				out = append(out, toPipelineJSON(&stored[i]))
			}

			return out, nil
		},
	}
}

func toPipelineJSON(p *dfdriver.Pipeline) subResourceJSON {
	return subResourceJSON{
		ID:         p.ID,
		Name:       p.Name,
		Type:       pipelineResourceType,
		ETag:       p.ETag,
		Properties: p.Properties,
	}
}
