package unitycatalog

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// schemaView is the JSON shape returned for a single schema (SchemaInfo).
type schemaView struct {
	Name                   string            `json:"name"`
	CatalogName            string            `json:"catalog_name"`
	FullName               string            `json:"full_name"`
	SchemaID               string            `json:"schema_id"`
	MetastoreID            string            `json:"metastore_id"`
	Comment                string            `json:"comment,omitempty"`
	StorageRoot            string            `json:"storage_root,omitempty"`
	PredictiveOptimization string            `json:"enable_predictive_optimization"`
	Properties             map[string]string `json:"properties,omitempty"`
	databricks.AuditView
}

// createSchemaRequest is the POST /schemas body (CreateSchema).
type createSchemaRequest struct {
	Name        string            `json:"name"`
	CatalogName string            `json:"catalog_name"`
	Comment     string            `json:"comment"`
	StorageRoot string            `json:"storage_root"`
	Properties  map[string]string `json:"properties"`
}

// updateSchemaRequest is the PATCH /schemas/{full_name} body (UpdateSchema).
type updateSchemaRequest struct {
	NewName                *string           `json:"new_name"`
	Comment                *string           `json:"comment"`
	Owner                  *string           `json:"owner"`
	PredictiveOptimization *string           `json:"enable_predictive_optimization"`
	Properties             map[string]string `json:"properties"`
}

// listSchemasResponse is the GET /schemas body.
type listSchemasResponse struct {
	Schemas []schemaView `json:"schemas"`
}

// serveSchemas routes the /schemas collection and /schemas/{full_name} item.
func (h *Handler) serveSchemas(w http.ResponseWriter, r *http.Request, fullName string) {
	if fullName == "" {
		h.serveSchemaCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		s, err := h.dp.GetSchema(ctx, scope.DataPlaneID(ctx), fullName)
		databricks.Reply(w, s, err, schemaToView)
	case http.MethodPatch:
		h.updateSchema(w, r, fullName)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteSchema(ctx, scope.DataPlaneID(ctx), fullName, databricks.Forced(r)))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveSchemaCollection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		h.createSchema(w, r)
	case http.MethodGet:
		list, err := h.dp.ListSchemas(ctx, scope.DataPlaneID(ctx), r.URL.Query().Get("catalog_name"))
		databricks.Reply(w, list, err, func(in []driver.Schema) listSchemasResponse {
			return listSchemasResponse{Schemas: databricks.Views(in, schemaToView)}
		})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createSchema(w http.ResponseWriter, r *http.Request) {
	var req createSchemaRequest
	if !decode(w, r, &req) {
		return
	}

	ctx := r.Context()
	s, err := h.dp.CreateSchema(ctx, scope.DataPlaneID(ctx), driver.SchemaConfig(req))
	databricks.Reply(w, s, err, schemaToView)
}

func (h *Handler) updateSchema(w http.ResponseWriter, r *http.Request, fullName string) {
	var req updateSchemaRequest
	if !decode(w, r, &req) {
		return
	}

	ctx := r.Context()
	s, err := h.dp.UpdateSchema(ctx, scope.DataPlaneID(ctx), fullName, driver.SchemaUpdate(req))
	databricks.Reply(w, s, err, schemaToView)
}

func schemaToView(s *driver.Schema) schemaView {
	return schemaView{
		Name: s.Name, CatalogName: s.CatalogName, FullName: s.FullName(), SchemaID: s.ID, MetastoreID: s.MetastoreID,
		Comment: s.Comment, StorageRoot: s.StorageRoot, PredictiveOptimization: s.PredictiveOptimization,
		Properties: s.Properties, AuditView: databricks.AuditView(s.Audit),
	}
}
