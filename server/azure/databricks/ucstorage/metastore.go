package ucstorage

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const cloudAzure = "azure"

type metastoreView struct {
	MetastoreID                  string `json:"metastore_id"`
	GlobalMetastoreID            string `json:"global_metastore_id"`
	Name                         string `json:"name"`
	Cloud                        string `json:"cloud"`
	Region                       string `json:"region,omitempty"`
	StorageRoot                  string `json:"storage_root,omitempty"`
	StorageRootCredentialID      string `json:"storage_root_credential_id,omitempty"`
	DeltaSharingScope            string `json:"delta_sharing_scope"`
	DeltaSharingOrganizationName string `json:"delta_sharing_organization_name,omitempty"`
	DeltaSharingTokenLifetime    int64  `json:"delta_sharing_recipient_token_lifetime_in_seconds,omitempty"`
	PrivilegeModelVersion        string `json:"privilege_model_version"`
	ExternalAccessEnabled        bool   `json:"external_access_enabled"`
	databricks.AuditView
}

type createMetastoreRequest struct {
	Name                  string `json:"name"`
	Region                string `json:"region"`
	StorageRoot           string `json:"storage_root"`
	ExternalAccessEnabled bool   `json:"external_access_enabled"`
}

type updateMetastoreRequest struct {
	NewName                      *string `json:"new_name"`
	Owner                        *string `json:"owner"`
	StorageRootCredentialID      *string `json:"storage_root_credential_id"`
	DeltaSharingScope            *string `json:"delta_sharing_scope"`
	DeltaSharingOrganizationName *string `json:"delta_sharing_organization_name"`
	DeltaSharingTokenLifetime    *int64  `json:"delta_sharing_recipient_token_lifetime_in_seconds"`
	PrivilegeModelVersion        *string `json:"privilege_model_version"`
	ExternalAccessEnabled        *bool   `json:"external_access_enabled"`
}

type listMetastoresResponse struct {
	Metastores []metastoreView `json:"metastores"`
}

func viewMetastore(m *driver.Metastore) metastoreView {
	return metastoreView{
		MetastoreID:                  m.ID,
		GlobalMetastoreID:            cloudAzure + ":" + m.Region + ":" + m.ID,
		Name:                         m.Name,
		Cloud:                        cloudAzure,
		Region:                       m.Region,
		StorageRoot:                  m.StorageRoot,
		StorageRootCredentialID:      m.StorageRootCredentialID,
		DeltaSharingScope:            m.DeltaSharingScope,
		DeltaSharingOrganizationName: m.DeltaSharingOrganizationName,
		DeltaSharingTokenLifetime:    m.DeltaSharingTokenLifetimeSeconds,
		PrivilegeModelVersion:        m.PrivilegeModelVersion,
		ExternalAccessEnabled:        m.ExternalAccessEnabled,
		AuditView:                    databricks.AuditView(m.Audit),
	}
}

func (h *Handler) serveMetastores(w http.ResponseWriter, r *http.Request, item string) {
	if item == "" {
		h.serveMetastoreCollection(w, r)

		return
	}

	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		m, err := h.dp.GetMetastore(ctx, scope.DataPlaneID(ctx), item)
		databricks.Reply(w, m, err, viewMetastore)
	case http.MethodPatch:
		h.updateMetastore(w, r, item)
	case http.MethodDelete:
		databricks.ReplyEmpty(w, h.dp.DeleteMetastore(ctx, scope.DataPlaneID(ctx), item, databricks.Forced(r)))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveMetastoreCollection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		h.createMetastore(w, r)
	case http.MethodGet:
		list, err := h.dp.ListMetastores(ctx, scope.DataPlaneID(ctx))
		databricks.Reply(w, list, err, func(in []driver.Metastore) listMetastoresResponse {
			return listMetastoresResponse{Metastores: databricks.Views(in, viewMetastore)}
		})
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) createMetastore(w http.ResponseWriter, r *http.Request) {
	var in createMetastoreRequest
	if !decode(w, r, &in) {
		return
	}

	ctx := r.Context()
	m, err := h.dp.CreateMetastore(ctx, scope.DataPlaneID(ctx), driver.MetastoreConfig(in))
	databricks.Reply(w, m, err, viewMetastore)
}

func (h *Handler) updateMetastore(w http.ResponseWriter, r *http.Request, id string) {
	var in updateMetastoreRequest
	if !decode(w, r, &in) {
		return
	}

	ctx := r.Context()
	m, err := h.dp.UpdateMetastore(ctx, scope.DataPlaneID(ctx), id, driver.MetastoreUpdate{
		NewName: in.NewName, Owner: in.Owner, StorageRootCredentialID: in.StorageRootCredentialID,
		DeltaSharingScope: in.DeltaSharingScope, DeltaSharingOrganizationName: in.DeltaSharingOrganizationName,
		DeltaSharingTokenLifetimeSeconds: in.DeltaSharingTokenLifetime,
		PrivilegeModelVersion:            in.PrivilegeModelVersion, ExternalAccessEnabled: in.ExternalAccessEnabled,
	})
	databricks.Reply(w, m, err, viewMetastore)
}
