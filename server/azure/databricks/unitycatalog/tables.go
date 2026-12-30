package unitycatalog

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// tableView is the JSON shape returned for a single table (TableInfo).
type tableView struct {
	Name             string            `json:"name"`
	CatalogName      string            `json:"catalog_name"`
	SchemaName       string            `json:"schema_name"`
	FullName         string            `json:"full_name"`
	TableID          string            `json:"table_id"`
	MetastoreID      string            `json:"metastore_id"`
	Comment          string            `json:"comment,omitempty"`
	TableType        string            `json:"table_type"`
	DataSourceFormat string            `json:"data_source_format"`
	StorageLocation  string            `json:"storage_location,omitempty"`
	Columns          json.RawMessage   `json:"columns,omitempty"`
	Properties       map[string]string `json:"properties,omitempty"`
	databricks.AuditView
}

// createTableRequest is the POST /tables body (CreateTableRequest).
type createTableRequest struct {
	Name             string            `json:"name"`
	CatalogName      string            `json:"catalog_name"`
	SchemaName       string            `json:"schema_name"`
	Comment          string            `json:"comment"`
	TableType        string            `json:"table_type"`
	DataSourceFormat string            `json:"data_source_format"`
	StorageLocation  string            `json:"storage_location"`
	Columns          json.RawMessage   `json:"columns"`
	Properties       map[string]string `json:"properties"`
}

// listTablesResponse is the GET /tables body.
type listTablesResponse struct {
	Tables []tableView `json:"tables"`
}

// serveTables routes the /tables collection and /tables/{full_name} item.
func (h *Handler) serveTables(w http.ResponseWriter, r *http.Request, fullName string) {
	if fullName == "" {
		h.serveTableCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		t, err := h.dp.GetTable(ctx, scope.DataPlaneID(ctx), fullName)
		databricks.Reply(w, t, err, tableToView)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteTable(ctx, scope.DataPlaneID(ctx), fullName))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveTableCollection(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()

	switch r.Method {
	case http.MethodPost:
		h.createTable(w, r)
	case http.MethodGet:
		list, err := h.dp.ListTables(ctx, scope.DataPlaneID(ctx), q.Get("catalog_name"), q.Get("schema_name"))
		databricks.Reply(w, list, err, func(in []driver.Table) listTablesResponse {
			return listTablesResponse{Tables: databricks.Views(in, tableToView)}
		})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createTable(w http.ResponseWriter, r *http.Request) {
	var req createTableRequest
	if !decode(w, r, &req) {
		return
	}

	ctx := r.Context()
	t, err := h.dp.CreateTable(ctx, scope.DataPlaneID(ctx), driver.TableConfig(req))
	databricks.Reply(w, t, err, tableToView)
}

func tableToView(t *driver.Table) tableView {
	return tableView{
		Name: t.Name, CatalogName: t.CatalogName, SchemaName: t.SchemaName, FullName: t.FullName(), TableID: t.ID,
		MetastoreID: t.MetastoreID, Comment: t.Comment, TableType: t.TableType, DataSourceFormat: t.DataSourceFormat,
		StorageLocation: t.StorageLocation, Columns: t.Columns, Properties: t.Properties, AuditView: databricks.AuditView(t.Audit),
	}
}
