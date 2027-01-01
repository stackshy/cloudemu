package datafactory

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const linkedServiceResourceType = "Microsoft.DataFactory/factories/linkedservices"

// linkedServiceJSON is the ARM wire representation of a Data Factory linked service.
// Azure Data Factory SubResource schemas serialize etag in lowercase.
type linkedServiceJSON struct {
	ID         string         `json:"id,omitempty"`
	Name       string         `json:"name,omitempty"`
	Type       string         `json:"type,omitempty"`
	ETag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

type linkedServiceListResult struct {
	Value    []linkedServiceJSON `json:"value"`
	NextLink string              `json:"nextLink,omitempty"`
}

func (h *Handler) serveLinkedServices(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, linkedServiceMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listLinkedServices(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putLinkedService(w, r, rp)
	case http.MethodGet:
		h.getLinkedService(w, r, rp)
	case http.MethodDelete:
		h.deleteLinkedService(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) putLinkedService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body linkedServiceJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	stored, err := h.df.CreateOrUpdateLinkedService(r.Context(), dfdriver.LinkedServiceConfig{
		Subscription:  rp.Subscription,
		ResourceGroup: rp.ResourceGroup,
		FactoryName:   rp.ResourceName,
		Name:          rp.SubResourceName,
		IfMatch:       strings.Join(r.Header.Values("If-Match"), ", "),
		Properties:    body.Properties,
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.Header().Set("ETag", stored.ETag)
	azurearm.WriteJSON(w, http.StatusOK, toLinkedServiceJSON(stored))
}

func (h *Handler) getLinkedService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	stored, notModified, err := h.df.GetLinkedService(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResourceName,
		strings.Join(r.Header.Values("If-None-Match"), ", "),
	)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.Header().Set("ETag", stored.ETag)

	if notModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toLinkedServiceJSON(stored))
}

func (h *Handler) deleteLinkedService(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.df.DeleteLinkedService(r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listLinkedServices(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	stored, err := h.df.ListLinkedServicesByFactory(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := linkedServiceListResult{Value: make([]linkedServiceJSON, 0, len(stored))}
	for i := range stored {
		out.Value = append(out.Value, toLinkedServiceJSON(&stored[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func toLinkedServiceJSON(ls *dfdriver.LinkedService) linkedServiceJSON {
	return linkedServiceJSON{
		ID:         ls.ID,
		Name:       ls.Name,
		Type:       linkedServiceResourceType,
		ETag:       ls.ETag,
		Properties: ls.Properties,
	}
}
