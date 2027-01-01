package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type getBlockPublicAccessOutput struct {
	Configuration driver.BlockPublicAccessConfiguration `json:"BlockPublicAccessConfiguration"`
	Metadata      blockPublicAccessMetadataWire         `json:"BlockPublicAccessConfigurationMetadata"`
}

type blockPublicAccessMetadataWire struct {
	CreationDateTime *float64 `json:"CreationDateTime"`
	CreatedByArn     string   `json:"CreatedByArn"`
}

type putBlockPublicAccessInput struct {
	Configuration *driver.BlockPublicAccessConfiguration `json:"BlockPublicAccessConfiguration"`
}

// getBlockPublicAccess handles GetBlockPublicAccessConfiguration.
func (h *Handler) getBlockPublicAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, _ *struct{}) (any, error) {
		b, err := h.store.GetBlockPublicAccessConfiguration(ctx)
		if err != nil {
			return nil, err
		}

		return getBlockPublicAccessOutput{
			Configuration: b.Configuration,
			Metadata:      blockPublicAccessMetadataWire{CreationDateTime: epoch(b.Created), CreatedByArn: b.CreatedByArn},
		}, nil
	})
}

// putBlockPublicAccess handles PutBlockPublicAccessConfiguration.
func (h *Handler) putBlockPublicAccess(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *putBlockPublicAccessInput) (any, error) {
		return struct{}{}, h.store.PutBlockPublicAccessConfiguration(ctx, in.Configuration)
	})
}
