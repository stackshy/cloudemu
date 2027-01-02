package deployments

import (
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

// calculateTemplateHash answers the provider-wide template hash action without
// creating a deployment.
func (h *Handler) calculateTemplateHash(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	hasher, ok := h.store.(driver.TemplateHasher)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "calculateTemplateHash is not implemented by the deployment store"))
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, azurearm.MaxBodyBytes))
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return
	}

	result, err := hasher.CalculateTemplateHash(r.Context(), raw)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, struct {
		MinifiedTemplate string `json:"minifiedTemplate"`
		TemplateHash     string `json:"templateHash"`
	}{
		MinifiedTemplate: result.MinifiedTemplate,
		TemplateHash:     result.TemplateHash,
	})
}
