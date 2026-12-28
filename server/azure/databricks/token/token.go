// Package token implements the Databricks personal-access-token data-plane REST
// API (the /api/2.0/token surface served at the workspace URL) as a
// server.Handler. Point the real github.com/databricks/databricks-sdk-go
// WorkspaceClient at a server registered with this handler and w.Tokens.Create,
// w.Tokens.ListAll, and w.Tokens.Delete work end-to-end.
//
// Covered endpoints:
//
//	POST /api/2.0/token/create
//	GET  /api/2.0/token/list
//	POST /api/2.0/token/delete
package token

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 1 << 20

// Segment indices and counts for /api/{ver}/token/{action} paths.
const (
	segAPI      = 0
	segResource = 2
	segAction   = 3
	minSegs     = 4
)

const resToken = "token"

// Action path segments.
const (
	actCreate = "create"
	actList   = "list"
	actDelete = "delete"
)

// Databricks error codes.
const (
	codeInvalid   = "INVALID_PARAMETER_VALUE"
	codeEndpoint  = "ENDPOINT_NOT_FOUND"
	codeMalformed = "MALFORMED_REQUEST"
)

// Handler serves the Databricks token data-plane REST API.
type Handler struct {
	dp driver.Tokens
}

// New returns a token handler backed by dp.
func New(dp driver.Tokens) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/token/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := split(r.URL.Path)
	if len(parts) < minSegs || parts[segAPI] != "api" {
		return false
	}

	return parts[segResource] == resToken
}

// Routes declares the Token API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resToken + "/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by action.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := split(r.URL.Path)
	if len(parts) < minSegs {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDatabricksEndpointNotFound, "unsupported path"))

		return
	}

	switch action := parts[segAction]; action {
	case actCreate:
		h.create(w, r)
	case actList:
		h.list(w, r)
	case actDelete:
		h.deleteToken(w, r)
	default:
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonDatabricksEndpointNotFound, "unknown action: "+action))
	}
}

// --- wire types ---

type tokenInfoJSON struct {
	TokenID      string `json:"token_id"`
	Comment      string `json:"comment,omitempty"`
	CreationTime int64  `json:"creation_time"`
	ExpiryTime   int64  `json:"expiry_time"`
}

type createRequest struct {
	Comment         string `json:"comment"`
	LifetimeSeconds int64  `json:"lifetime_seconds"`
}

type createResponse struct {
	TokenValue string        `json:"token_value"`
	TokenInfo  tokenInfoJSON `json:"token_info"`
}

type listResponse struct {
	TokenInfos []tokenInfoJSON `json:"token_infos"`
}

type deleteRequest struct {
	TokenID string `json:"token_id"`
}

// --- ops ---

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	var in createRequest
	if !decode(w, r, &in) {
		return
	}

	value, info, err := h.dp.CreateToken(r.Context(), scope.DataPlaneID(r.Context()), in.Comment,
		time.Duration(in.LifetimeSeconds)*time.Second)
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, createResponse{TokenValue: value, TokenInfo: toJSON(info)})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)

		return
	}

	tokens, err := h.dp.ListTokens(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]tokenInfoJSON, 0, len(tokens))
	for i := range tokens {
		out = append(out, toJSON(&tokens[i]))
	}

	writeJSON(w, listResponse{TokenInfos: out})
}

func (h *Handler) deleteToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	var in deleteRequest
	if !decode(w, r, &in) {
		return
	}

	if err := h.dp.DeleteToken(r.Context(), scope.DataPlaneID(r.Context()), in.TokenID); err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// --- helpers ---

func toJSON(info *driver.TokenInfo) tokenInfoJSON {
	return tokenInfoJSON{TokenID: info.ID, Comment: info.Comment, CreationTime: info.CreatedAt, ExpiryTime: info.ExpiresAt}
}

// split strips the leading/trailing slashes and returns the path segments.
func split(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonDatabricksMalformedRequest, "invalid JSON: "+err.Error()))

		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr writes err as the API answers it.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteJSONDataPlaneCErr(w, azurearm.DatabricksErrors(), err)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}
