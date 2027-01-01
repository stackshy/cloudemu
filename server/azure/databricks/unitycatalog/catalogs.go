package unitycatalog

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	catalogManaged = "MANAGED_CATALOG"
	catalogShared  = "DELTASHARING_CATALOG"
	catalogForeign = "FOREIGN_CATALOG"
)

// catalogView is the JSON shape returned for a single catalog (CatalogInfo).
type catalogView struct {
	Name                   string            `json:"name"`
	FullName               string            `json:"full_name"`
	Comment                string            `json:"comment,omitempty"`
	MetastoreID            string            `json:"metastore_id"`
	CatalogType            string            `json:"catalog_type"`
	SecurableType          string            `json:"securable_type"`
	IsolationMode          string            `json:"isolation_mode"`
	PredictiveOptimization string            `json:"enable_predictive_optimization"`
	StorageRoot            string            `json:"storage_root,omitempty"`
	ConnectionName         string            `json:"connection_name,omitempty"`
	ProviderName           string            `json:"provider_name,omitempty"`
	ShareName              string            `json:"share_name,omitempty"`
	Properties             map[string]string `json:"properties,omitempty"`
	Options                map[string]string `json:"options,omitempty"`
	databricks.AuditView
}

// createCatalogRequest is the POST /catalogs body (CreateCatalog).
type createCatalogRequest struct {
	Name           string            `json:"name"`
	Comment        string            `json:"comment"`
	StorageRoot    string            `json:"storage_root"`
	ConnectionName string            `json:"connection_name"`
	ProviderName   string            `json:"provider_name"`
	ShareName      string            `json:"share_name"`
	Properties     map[string]string `json:"properties"`
	Options        map[string]string `json:"options"`
}

// updateCatalogRequest is the PATCH /catalogs/{name} body (UpdateCatalog).
type updateCatalogRequest struct {
	NewName                *string           `json:"new_name"`
	Comment                *string           `json:"comment"`
	Owner                  *string           `json:"owner"`
	IsolationMode          *string           `json:"isolation_mode"`
	PredictiveOptimization *string           `json:"enable_predictive_optimization"`
	Properties             map[string]string `json:"properties"`
	Options                map[string]string `json:"options"`
}

// listCatalogsResponse is the GET /catalogs body.
type listCatalogsResponse struct {
	Catalogs []catalogView `json:"catalogs"`
}

// serveCatalogs routes the /catalogs collection and /catalogs/{name} item.
func (h *Handler) serveCatalogs(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" {
		h.serveCatalogCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		c, err := h.dp.GetCatalog(ctx, scope.DataPlaneID(ctx), name)
		databricks.Reply(w, c, err, catalogToView)
	case http.MethodPatch:
		h.updateCatalog(w, r, name)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteCatalog(ctx, scope.DataPlaneID(ctx), name, databricks.Forced(r)))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveCatalogCollection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		h.createCatalog(w, r)
	case http.MethodGet:
		list, err := h.dp.ListCatalogs(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.Catalog) listCatalogsResponse {
			return listCatalogsResponse{Catalogs: databricks.Views(in, catalogToView)}
		})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createCatalog(w http.ResponseWriter, r *http.Request) {
	var req createCatalogRequest
	if !decode(w, r, &req) {
		return
	}

	ctx := r.Context()
	c, err := h.dp.CreateCatalog(ctx, scope.DataPlaneID(ctx), driver.CatalogConfig(req))
	databricks.Reply(w, c, err, catalogToView)
}

func (h *Handler) updateCatalog(w http.ResponseWriter, r *http.Request, name string) {
	var req updateCatalogRequest
	if !decode(w, r, &req) {
		return
	}

	ctx := r.Context()
	c, err := h.dp.UpdateCatalog(ctx, scope.DataPlaneID(ctx), name, driver.CatalogUpdate(req))
	databricks.Reply(w, c, err, catalogToView)
}

func catalogToView(c *driver.Catalog) catalogView {
	v := catalogView{
		Name: c.Name, FullName: c.Name, Comment: c.Comment, MetastoreID: c.MetastoreID,
		CatalogType: catalogManaged, SecurableType: "CATALOG", IsolationMode: c.IsolationMode,
		PredictiveOptimization: c.PredictiveOptimization, StorageRoot: c.StorageRoot,
		ConnectionName: c.ConnectionName, ProviderName: c.ProviderName, ShareName: c.ShareName,
		Properties: c.Properties, Options: c.Options, AuditView: databricks.AuditView(c.Audit),
	}

	switch {
	case c.ShareName != "":
		v.CatalogType = catalogShared
	case c.ConnectionName != "":
		v.CatalogType = catalogForeign
	}

	return v
}
