// Package hostmeta serves the Databricks host-metadata discovery endpoint
// (GET /.well-known/databricks-config) as a server.Handler.
//
// The real github.com/databricks/databricks-sdk-go config resolver fetches
// this endpoint on first use to detect the host type (workspace vs. account)
// and back-fill the cloud, workspace id, and OIDC discovery URL. Without it the
// SDK logs a "Failed to resolve host metadata" WARN and falls back to user
// config. The document names the workspace the host belongs to.
package hostmeta

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// metadataPath is the discovery endpoint the SDK fetches at {host}/...
const metadataPath = "/.well-known/databricks-config"

// hostTypeWorkspace is the wire value for a workspace host. The SDK normalizes
// it (lower-cased) to config.WorkspaceHost; it does not accept the
// "WORKSPACE_HOST" enum spelling on the wire.
const hostTypeWorkspace = "workspace"

// Handler serves the Databricks host-metadata discovery endpoint.
type Handler struct {
	workspaces driver.CurrentUsers
}

// New returns a host-metadata handler. workspaces tells the workspace id of
// the request, the same number SCIM /Me reports; with nil the document
// has none.
func New(workspaces driver.CurrentUsers) *Handler { return &Handler{workspaces: workspaces} }

// claims accepts GET /.well-known/databricks-config.
func (*Handler) claims(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == metadataPath
}

// Routes declares the host metadata document.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: metadataPath, Methods: []string{http.MethodGet}}, Owns: h.claims,
	}})
}

// metadata mirrors the fields databricks-sdk-go reads from the discovery
// endpoint (config.HostMetadata).
type metadata struct {
	HostType                            string   `json:"host_type"`
	Cloud                               string   `json:"cloud"`
	WorkspaceID                         string   `json:"workspace_id,omitempty"`
	OIDCEndpoint                        string   `json:"oidc_endpoint"`
	TokenFederationDefaultOIDCAudiences []string `json:"token_federation_default_oidc_audiences"`
}

// ServeHTTP returns a workspace-host metadata document for the requesting host.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	workspaceID, err := h.workspaceID(r)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error_code": "RESOURCE_DOES_NOT_EXIST", "message": cerrors.Message(err)})

		return
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	tokenURL := scheme + "://" + r.Host + "/oidc/v1/token"

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(metadata{
		HostType:                            hostTypeWorkspace,
		Cloud:                               "Azure",
		WorkspaceID:                         workspaceID,
		OIDCEndpoint:                        tokenURL,
		TokenFederationDefaultOIDCAudiences: []string{tokenURL},
	})
}

// workspaceID returns the id of the workspace r belongs to.
func (h *Handler) workspaceID(r *http.Request) (string, error) {
	if h.workspaces == nil {
		return "", nil
	}

	u, err := h.workspaces.CurrentUser(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		return "", err
	}

	return strconv.FormatInt(u.WorkspaceID, 10), nil
}
