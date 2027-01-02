package datafactory

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const linkedServiceResourceType = "Microsoft.DataFactory/factories/linkedservices"

// subResourceJSON is the ARM wire representation of a Data Factory child resource.
// Azure Data Factory SubResource schemas serialize etag in lowercase.
type subResourceJSON struct {
	ID         string         `json:"id,omitempty"`
	Name       string         `json:"name,omitempty"`
	Type       string         `json:"type,omitempty"`
	ETag       string         `json:"etag,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

type subResourceListResult struct {
	Value    []subResourceJSON `json:"value"`
	NextLink string            `json:"nextLink,omitempty"`
}

type subResourceOps struct {
	put  func(context.Context, *azurearm.ResourcePath, string, map[string]any) (subResourceJSON, error)
	get  func(context.Context, *azurearm.ResourcePath, string) (subResourceJSON, bool, error)
	del  func(context.Context, *azurearm.ResourcePath) (bool, error)
	list func(context.Context, *azurearm.ResourcePath) ([]subResourceJSON, error)
}

func (h *Handler) serveLinkedServices(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	ops := h.linkedServiceOps()
	h.serveSubResourceOps(w, r, rp, &ops)
}

//nolint:dupl // distinct driver calls for linked service and dataset CRUD.
func (h *Handler) linkedServiceOps() subResourceOps {
	return subResourceOps{
		put: func(ctx context.Context, rp *azurearm.ResourcePath, ifMatch string, props map[string]any) (subResourceJSON, error) {
			stored, err := h.df.CreateOrUpdateLinkedService(ctx, dfdriver.LinkedServiceConfig{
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

			return toLinkedServiceJSON(stored), nil
		},
		get: func(ctx context.Context, rp *azurearm.ResourcePath, ifNoneMatch string) (subResourceJSON, bool, error) {
			stored, notModified, err := h.df.GetLinkedService(
				ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName, ifNoneMatch,
			)
			if err != nil {
				return subResourceJSON{}, false, err
			}

			return toLinkedServiceJSON(stored), notModified, nil
		},
		del: func(ctx context.Context, rp *azurearm.ResourcePath) (bool, error) {
			return h.df.DeleteLinkedService(ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		},
		list: func(ctx context.Context, rp *azurearm.ResourcePath) ([]subResourceJSON, error) {
			stored, err := h.df.ListLinkedServicesByFactory(ctx, rp.ResourceGroup, rp.ResourceName)
			if err != nil {
				return nil, err
			}

			out := make([]subResourceJSON, 0, len(stored))
			for i := range stored {
				out = append(out, toLinkedServiceJSON(&stored[i]))
			}

			return out, nil
		},
	}
}

func toLinkedServiceJSON(ls *dfdriver.LinkedService) subResourceJSON {
	return subResourceJSON{
		ID:         ls.ID,
		Name:       ls.Name,
		Type:       linkedServiceResourceType,
		ETag:       ls.ETag,
		Properties: ls.Properties,
	}
}

func (h *Handler) serveSubResourceOps(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, ops *subResourceOps) {
	if azurearm.TooDeep(w, r, rp, subResourceMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		items, err := ops.list(r.Context(), rp)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, subResourceListResult{Value: items})

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putSubResource(w, r, rp, ops)
	case http.MethodGet:
		h.getSubResource(w, r, rp, ops)
	case http.MethodDelete:
		h.deleteSubResource(w, r, rp, ops)
	default:
		writeMethodNotAllowed(w)
	}
}

func (*Handler) putSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, ops *subResourceOps) {
	var body subResourceJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	stored, err := ops.put(r.Context(), rp, strings.Join(r.Header.Values("If-Match"), ", "), body.Properties)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.Header().Set("ETag", stored.ETag)
	azurearm.WriteJSON(w, http.StatusOK, stored)
}

func (*Handler) getSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, ops *subResourceOps) {
	stored, notModified, err := ops.get(r.Context(), rp, strings.Join(r.Header.Values("If-None-Match"), ", "))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.Header().Set("ETag", stored.ETag)

	if notModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, stored)
}

func (*Handler) deleteSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, ops *subResourceOps) {
	existed, err := ops.del(r.Context(), rp)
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
