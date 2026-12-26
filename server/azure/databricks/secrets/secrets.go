// Package secrets emulates the Databricks Secrets data-plane REST API
// (the /api/2.0/secrets/... surface served at the workspace URL) as a
// server.Handler. Point the real github.com/databricks/databricks-sdk-go
// WorkspaceClient at a server registered with this handler and the
// w.Secrets.* operations work end-to-end.
//
// Covered endpoints:
//
//	POST     /api/2.0/secrets/scopes/{create,delete}
//	GET      /api/2.0/secrets/scopes/list
//	POST     /api/2.0/secrets/{put,delete}
//	GET      /api/2.0/secrets/{get,list}
//	POST     /api/2.0/secrets/acls/{put,delete}
//	GET      /api/2.0/secrets/acls/{get,list}
package secrets

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 5 << 20

// minSegs is the [api, ver, secrets, action] segment count; nested
// scopes/acls paths add a fifth action segment.
const (
	minSegs    = 4
	nestedSegs = 5
)

// resource / sub-resource path segments.
const (
	resSecrets = "secrets"
	subScopes  = "scopes"
	subAcls    = "acls"
)

// action path segments.
const (
	actCreate = "create"
	actDelete = "delete"
	actList   = "list"
	actPut    = "put"
	actGet    = "get"
)

// Databricks error codes.
const (
	codeMalformed    = "MALFORMED_REQUEST"
	codeNotAllowed   = "INVALID_PARAMETER_VALUE"
	codeNotFoundPath = "ENDPOINT_NOT_FOUND"
)

// Handler serves the Databricks Secrets data-plane REST API.
type Handler struct {
	dp driver.Secrets
}

// New returns a Secrets handler backed by dp.
func New(dp driver.Secrets) *Handler { return &Handler{dp: dp} }

// route binds an action to its required HTTP method and handler.
type route struct {
	method string
	fn     func(http.ResponseWriter, *http.Request)
}

// claims accepts /api/{ver}/secrets/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)

	return len(parts) >= minSegs && parts[0] == "api" && parts[2] == resSecrets
}

// Routes declares the Secrets API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resSecrets + "/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by sub-resource and action.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < minSegs {
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	switch parts[3] {
	case subScopes:
		serveNested(w, r, parts, h.scopeRoutes())
	case subAcls:
		serveNested(w, r, parts, h.aclRoutes())
	default:
		dispatch(w, r, parts[3], h.secretRoutes())
	}
}

func (h *Handler) scopeRoutes() map[string]route {
	return map[string]route{
		actCreate: {http.MethodPost, h.createScope},
		actDelete: {http.MethodPost, h.deleteScope},
		actList:   {http.MethodGet, h.listScopes},
	}
}

func (h *Handler) secretRoutes() map[string]route {
	return map[string]route{
		actPut:    {http.MethodPost, h.putSecret},
		actDelete: {http.MethodPost, h.deleteSecret},
		actList:   {http.MethodGet, h.listSecrets},
		actGet:    {http.MethodGet, h.getSecret},
	}
}

func (h *Handler) aclRoutes() map[string]route {
	return map[string]route{
		actPut:    {http.MethodPost, h.putACL},
		actDelete: {http.MethodPost, h.deleteACL},
		actGet:    {http.MethodGet, h.getACL},
		actList:   {http.MethodGet, h.listACLs},
	}
}

// serveNested routes nested /secrets/{scopes,acls}/{action} paths.
func serveNested(w http.ResponseWriter, r *http.Request, parts []string, routes map[string]route) {
	if len(parts) < nestedSegs {
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	dispatch(w, r, parts[4], routes)
}

// dispatch looks up action, enforces the method, and invokes the handler.
func dispatch(w http.ResponseWriter, r *http.Request, action string, routes map[string]route) {
	rt, ok := routes[action]
	if !ok {
		writeError(w, http.StatusNotFound, codeNotFoundPath, "unknown action: "+action)

		return
	}

	if r.Method != rt.method {
		writeError(w, http.StatusMethodNotAllowed, codeNotAllowed, "method not allowed")

		return
	}

	rt.fn(w, r)
}

// answer writes an empty object, or err.
func answer(w http.ResponseWriter, err error) {
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// --- scope ops ---

type createScopeRequest struct {
	Scope                  string `json:"scope"`
	InitialManagePrincipal string `json:"initial_manage_principal,omitempty"`
	ScopeBackendType       string `json:"scope_backend_type,omitempty"`
}

func (h *Handler) createScope(w http.ResponseWriter, r *http.Request) {
	var in createScopeRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.CreateSecretScope(r.Context(), scope.DataPlaneID(r.Context()),
		driver.SecretScope{Name: in.Scope, BackendType: in.ScopeBackendType}))
}

type scopeRequest struct {
	Scope string `json:"scope"`
}

func (h *Handler) deleteScope(w http.ResponseWriter, r *http.Request) {
	var in scopeRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.DeleteSecretScope(r.Context(), scope.DataPlaneID(r.Context()), in.Scope))
}

type secretScopeJSON struct {
	Name        string `json:"name"`
	BackendType string `json:"backend_type"`
}

type listScopesResponse struct {
	Scopes []secretScopeJSON `json:"scopes"`
}

func (h *Handler) listScopes(w http.ResponseWriter, r *http.Request) {
	scopes, err := h.dp.ListSecretScopes(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]secretScopeJSON, 0, len(scopes))
	for _, sc := range scopes {
		out = append(out, secretScopeJSON{Name: sc.Name, BackendType: sc.BackendType})
	}

	writeJSON(w, listScopesResponse{Scopes: out})
}

// --- secret ops ---

type putSecretRequest struct {
	Scope       string `json:"scope"`
	Key         string `json:"key"`
	StringValue string `json:"string_value"`
}

func (h *Handler) putSecret(w http.ResponseWriter, r *http.Request) {
	var in putSecretRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.PutSecret(r.Context(), scope.DataPlaneID(r.Context()), in.Scope, in.Key, in.StringValue))
}

type deleteSecretRequest struct {
	Scope string `json:"scope"`
	Key   string `json:"key"`
}

func (h *Handler) deleteSecret(w http.ResponseWriter, r *http.Request) {
	var in deleteSecretRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.DeleteSecret(r.Context(), scope.DataPlaneID(r.Context()), in.Scope, in.Key))
}

type secretMetadataJSON struct {
	Key                  string `json:"key"`
	LastUpdatedTimestamp int64  `json:"last_updated_timestamp"`
}

type listSecretsResponse struct {
	Secrets []secretMetadataJSON `json:"secrets"`
}

func (h *Handler) listSecrets(w http.ResponseWriter, r *http.Request) {
	secrets, err := h.dp.ListSecrets(r.Context(), scope.DataPlaneID(r.Context()), r.URL.Query().Get("scope"))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]secretMetadataJSON, 0, len(secrets))
	for _, s := range secrets {
		out = append(out, secretMetadataJSON{Key: s.Key, LastUpdatedTimestamp: s.LastUpdated})
	}

	writeJSON(w, listSecretsResponse{Secrets: out})
}

type getSecretResponse struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (h *Handler) getSecret(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	value, err := h.dp.GetSecret(r.Context(), scope.DataPlaneID(r.Context()), q.Get("scope"), q.Get("key"))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, getSecretResponse{Key: q.Get("key"), Value: base64.StdEncoding.EncodeToString([]byte(value))})
}

// --- acl ops ---

type putACLRequest struct {
	Scope      string `json:"scope"`
	Principal  string `json:"principal"`
	Permission string `json:"permission"`
}

func (h *Handler) putACL(w http.ResponseWriter, r *http.Request) {
	var in putACLRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.PutSecretACL(r.Context(), scope.DataPlaneID(r.Context()), in.Scope,
		driver.SecretACL{Principal: in.Principal, Permission: in.Permission}))
}

type deleteACLRequest struct {
	Scope     string `json:"scope"`
	Principal string `json:"principal"`
}

func (h *Handler) deleteACL(w http.ResponseWriter, r *http.Request) {
	var in deleteACLRequest
	if !decode(w, r, &in) {
		return
	}

	answer(w, h.dp.DeleteSecretACL(r.Context(), scope.DataPlaneID(r.Context()), in.Scope, in.Principal))
}

type aclItemJSON struct {
	Principal  string `json:"principal"`
	Permission string `json:"permission"`
}

func (h *Handler) getACL(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	acl, err := h.dp.GetSecretACL(r.Context(), scope.DataPlaneID(r.Context()), q.Get("scope"), q.Get("principal"))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, aclItemJSON{Principal: acl.Principal, Permission: acl.Permission})
}

type listACLsResponse struct {
	Items []aclItemJSON `json:"items"`
}

func (h *Handler) listACLs(w http.ResponseWriter, r *http.Request) {
	acls, err := h.dp.ListSecretACLs(r.Context(), scope.DataPlaneID(r.Context()), r.URL.Query().Get("scope"))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]aclItemJSON, 0, len(acls))
	for _, a := range acls {
		out = append(out, aclItemJSON{Principal: a.Principal, Permission: a.Permission})
	}

	writeJSON(w, listACLsResponse{Items: out})
}

// --- helpers ---

// splitPath strips surrounding slashes and returns the path segments.
// Path /api/2.0/secrets/scopes/create → [api, 2.0, secrets, scopes, create].
func splitPath(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, codeMalformed, "invalid JSON: "+err.Error())

		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// errorBody is the Databricks error envelope shape.
type errorBody struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{ErrorCode: code, Message: msg})
}
