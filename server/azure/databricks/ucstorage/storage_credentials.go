package ucstorage

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

type storageCredentialView struct {
	Name                  string          `json:"name"`
	FullName              string          `json:"full_name"`
	ID                    string          `json:"id"`
	Comment               string          `json:"comment,omitempty"`
	ReadOnly              bool            `json:"read_only"`
	AzureManagedIdentity  json.RawMessage `json:"azure_managed_identity,omitempty"`
	AzureServicePrincipal json.RawMessage `json:"azure_service_principal,omitempty"`
	MetastoreID           string          `json:"metastore_id"`
	IsolationMode         string          `json:"isolation_mode"`
	databricks.AuditView
}

type createStorageCredentialRequest struct {
	Name                  string          `json:"name"`
	Comment               string          `json:"comment"`
	ReadOnly              bool            `json:"read_only"`
	AzureManagedIdentity  json.RawMessage `json:"azure_managed_identity"`
	AzureServicePrincipal json.RawMessage `json:"azure_service_principal"`
}

type updateStorageCredentialRequest struct {
	NewName               *string         `json:"new_name"`
	Comment               *string         `json:"comment"`
	Owner                 *string         `json:"owner"`
	IsolationMode         *string         `json:"isolation_mode"`
	ReadOnly              *bool           `json:"read_only"`
	AzureManagedIdentity  json.RawMessage `json:"azure_managed_identity"`
	AzureServicePrincipal json.RawMessage `json:"azure_service_principal"`
}

type listStorageCredentialsResponse struct {
	StorageCredentials []storageCredentialView `json:"storage_credentials"`
}

func viewStorageCredential(c *driver.StorageCredential) storageCredentialView {
	return storageCredentialView{
		Name:                  c.Name,
		FullName:              c.Name,
		ID:                    c.ID,
		Comment:               c.Comment,
		ReadOnly:              c.ReadOnly,
		AzureManagedIdentity:  c.AzureManagedIdentity,
		AzureServicePrincipal: withoutSecret(c.AzureServicePrincipal),
		MetastoreID:           c.MetastoreID,
		IsolationMode:         c.IsolationMode,
		AuditView:             databricks.AuditView(c.Audit),
	}
}

// withoutSecret drops the client secret, which Databricks never sends back.
func withoutSecret(principal json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(principal, &fields); err != nil || fields == nil {
		return nil
	}

	delete(fields, "client_secret")

	out, err := json.Marshal(fields)
	if err != nil {
		return nil
	}

	return out
}

func (h *Handler) serveStorageCredentials(w http.ResponseWriter, r *http.Request, item string) {
	if item == "" {
		h.serveStorageCredentialCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		c, err := h.dp.GetStorageCredential(ctx, scope.DataPlaneID(ctx), item)
		databricks.Reply(w, c, err, viewStorageCredential)
	case http.MethodPatch:
		var in updateStorageCredentialRequest
		if !decode(w, r, &in) {
			return
		}

		c, err := h.dp.UpdateStorageCredential(ctx, scope.DataPlaneID(ctx), item, driver.StorageCredentialUpdate(in))
		databricks.Reply(w, c, err, viewStorageCredential)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteStorageCredential(ctx, scope.DataPlaneID(ctx), item, databricks.Forced(r)))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveStorageCredentialCollection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		var in createStorageCredentialRequest
		if !decode(w, r, &in) {
			return
		}

		c, err := h.dp.CreateStorageCredential(ctx, scope.DataPlaneID(ctx), driver.StorageCredentialConfig(in))
		databricks.Reply(w, c, err, viewStorageCredential)
	case http.MethodGet:
		list, err := h.dp.ListStorageCredentials(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.StorageCredential) listStorageCredentialsResponse {
			return listStorageCredentialsResponse{StorageCredentials: databricks.Views(in, viewStorageCredential)}
		})
	default:
		methodNotAllowed(w)
	}
}
