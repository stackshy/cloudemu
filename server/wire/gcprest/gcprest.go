// Package gcprest provides shared HTTP wire-format helpers for GCP Compute
// (and other GCP REST APIs) JSON handlers.
//
// GCP REST URLs share a common shape:
//
//	/compute/v1/projects/{project}/zones/{zone}/{type}
//	/compute/v1/projects/{project}/zones/{zone}/{type}/{name}
//	/compute/v1/projects/{project}/zones/{zone}/{type}/{name}/{action}
//	/compute/v1/projects/{project}/global/{type}
//	/compute/v1/projects/{project}/regions/{region}/{type}
//
// Mutating operations return Operation envelopes that real GCP SDKs poll on
// `selfLink` until status=DONE. Our mock returns DONE immediately.
package gcprest

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// ContentType is the JSON content type used by all REST responses.
const ContentType = "application/json"

// MaxBodyBytes caps incoming request bodies. GCP Compute Insert bodies for an
// instance are typically a few KB; 1 MiB is plenty of headroom.
const MaxBodyBytes = 1 << 20

// BasePrefix is the URL prefix that identifies a GCP Compute API request.
const BasePrefix = "/compute/v1/"

// Scope values used in GCP REST URL paths.
const (
	ScopeZones      = "zones"
	ScopeRegions    = "regions"
	ScopeGlobal     = "global"
	ScopeAggregated = "aggregated"
)

// scopePairLen is the number of path segments consumed by a scope/{name} pair
// like zones/us-central1-a.
const scopePairLen = 2

// ResourcePath is a parsed GCP REST URL path.
type ResourcePath struct {
	Project      string
	Scope        string // "zones", "regions", "global"
	ScopeName    string // zone/region name; empty when Scope=="global"
	ResourceType string // e.g. "instances", "operations"
	ResourceName string // empty for collection paths
	Action       string // e.g. "start", "stop", "reset"; empty for resource ops
}

// ParsePath extracts GCP REST path components from urlPath. Returns ok=false
// when the path doesn't match the /compute/v1/projects/... shape.
func ParsePath(urlPath string) (ResourcePath, bool) {
	if !strings.HasPrefix(urlPath, BasePrefix) {
		return ResourcePath{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, BasePrefix), "/")
	if len(parts) < 2 || parts[0] != "projects" {
		return ResourcePath{}, false
	}

	rp := ResourcePath{Project: parts[1]}

	i := 2
	if i >= len(parts) {
		return rp, true
	}

	next, ok := parseScope(parts, i, &rp)
	if !ok {
		return ResourcePath{}, false
	}

	parseTrailing(parts, next, &rp)

	return rp, true
}

// parseScope reads the scope segment ("zones/{z}", "regions/{r}", or
// "global") into rp. Returns the next index to inspect and ok=false on a
// malformed scope.
func parseScope(parts []string, i int, rp *ResourcePath) (int, bool) {
	switch parts[i] {
	case ScopeZones, ScopeRegions:
		if i+1 >= len(parts) {
			return i, false
		}

		rp.Scope = parts[i]
		rp.ScopeName = parts[i+1]

		return i + scopePairLen, true
	case ScopeGlobal:
		rp.Scope = ScopeGlobal

		return i + 1, true
	case ScopeAggregated:
		rp.Scope = ScopeAggregated

		return i + 1, true
	default:
		return i, false
	}
}

// parseTrailing records {type} / {name} / {action} segments if present.
func parseTrailing(parts []string, i int, rp *ResourcePath) {
	if i < len(parts) {
		rp.ResourceType = parts[i]
		i++
	}

	if i < len(parts) {
		rp.ResourceName = parts[i]
		i++
	}

	if i < len(parts) {
		rp.Action = parts[i]
	}
}

// WriteJSON writes v as a JSON response with status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

// errorEnvelope is the GCP error response shape.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    int           `json:"code"`
	Message string        `json:"message"`
	Errors  []errorDetail `json:"errors,omitempty"`
	Status  string        `json:"status,omitempty"`
	Details []any         `json:"details,omitempty"`
}

type errorDetail struct {
	Message string `json:"message"`
	Domain  string `json:"domain,omitempty"`
	Reason  string `json:"reason"`
}

// google.rpc.Code enum NAMEs used by the mapping below. Kept as named
// constants because they are referenced from both canonicalStatus (as the
// mapped result) and isCanonicalCode (as the already-canonical passthrough set).
const (
	codeInvalidArgument    = "INVALID_ARGUMENT"
	codeNotFound           = "NOT_FOUND"
	codeAlreadyExists      = "ALREADY_EXISTS"
	codeFailedPrecondition = "FAILED_PRECONDITION"
	codeAborted            = "ABORTED"
	codePermissionDenied   = "PERMISSION_DENIED"
	codeResourceExhausted  = "RESOURCE_EXHAUSTED"
	codeUnimplemented      = "UNIMPLEMENTED"
	codeUnavailable        = "UNAVAILABLE"
	codeInternal           = "INTERNAL"
	codeUnauthenticated    = "UNAUTHENTICATED"
)

// canonicalStatus maps a Google JSON-API error `reason` (the camelCase token
// carried in errors[].reason, e.g. "notFound") to the canonical
// google.rpc.Code enum NAME real GCP returns in the top-level `status` field
// (all-caps SNAKE_CASE, e.g. "NOT_FOUND"). See
// https://cloud.google.com/apis/design/errors and the google.rpc.Code enum.
// Reasons without a canonical code (e.g. HTTP 405 "methodNotAllowed", which has
// no google.rpc.Code) return "" so the omitempty `status` field is dropped,
// matching real GCP, which omits `status` for those responses.
func canonicalStatus(reason string) string {
	// Some callers (e.g. eventarc, fcm, vertexai) already pass a canonical
	// google.rpc.Code NAME as the reason. Return it unchanged so a canonical
	// input is never silently dropped by the camelCase mapping below.
	if isCanonicalCode(reason) {
		return reason
	}

	return camelReasonToCode(reason)
}

// camelReasonToCode maps a camelCase JSON-API reason token to its canonical
// google.rpc.Code NAME, or "" when the reason has no canonical code.
func camelReasonToCode(reason string) string {
	switch reason {
	case "notFound":
		return codeNotFound
	case "alreadyExists":
		return codeAlreadyExists
	case "invalid", "invalidArgument", "badRequest", "required":
		return codeInvalidArgument
	case reasonConditionNotMet, reasonFailedPrecondition, reasonResourceInUse,
		"containerNotEmpty", "cnameResourceRecordSetConflict":
		return codeFailedPrecondition
	case "aborted":
		return codeAborted
	case reasonForbidden:
		return codePermissionDenied
	case reasonRateLimit, reasonIPSpaceExhausted:
		return codeResourceExhausted
	case "notImplemented":
		return codeUnimplemented
	case "backendError":
		return codeUnavailable
	case "internalError":
		return codeInternal
	default:
		return ""
	}
}

// isCanonicalCode reports whether s is already one of the google.rpc.Code enum
// NAMEs (all-caps SNAKE_CASE). The set is explicit so a typo'd or garbage
// reason cannot pass through as if it were canonical. See
// https://github.com/googleapis/googleapis/blob/master/google/rpc/code.proto.
func isCanonicalCode(s string) bool {
	switch s {
	//nolint:misspell // google.rpc.Code enum name is CANCELLED (two Ls)
	case "OK", "CANCELLED", "UNKNOWN", codeInvalidArgument, "DEADLINE_EXCEEDED",
		codeNotFound, codeAlreadyExists, codePermissionDenied, codeResourceExhausted,
		codeFailedPrecondition, codeAborted, "OUT_OF_RANGE", codeUnimplemented,

		codeInternal, codeUnavailable, "DATA_LOSS", codeUnauthenticated:
		return true
	default:
		return false
	}
}

// WriteError writes a GCP-style JSON error response. reason is the Google
// JSON-API camelCase token surfaced in errors[].reason; the top-level `status`
// field carries the canonical google.rpc.Code NAME derived from it.
func WriteError(w http.ResponseWriter, status int, reason, msg string) {
	writeEntry(w, Entry{HTTP: status, Status: canonicalStatus(reason), Reason: reason}, msg)
}

// reasonRateLimit is the reason of a throttled call.
const reasonRateLimit = "rateLimitExceeded"

// reasonIPSpaceExhausted is the reason Compute gives, with HTTP 400, when a
// subnetwork has no free IP left.
const reasonIPSpaceExhausted = "IP_SPACE_EXHAUSTED"

// reasonForbidden is the reason of a call the caller may not make.
const reasonForbidden = "forbidden"

// Reasons of a failed precondition: the general one, a fingerprint or generation
// that is not the current one, and a resource still in use.
const (
	reasonFailedPrecondition = "failedPrecondition"
	reasonConditionNotMet    = "conditionNotMet"
	reasonResourceInUse      = "resourceInUseByAnotherResource"
	reasonDatasetInUse       = "resourceInUse"
)

// Entry is how a Google REST API answers one error: the HTTP status, the
// google.rpc.Code name and the reason token of errors[0].
type Entry struct {
	HTTP   int
	Status string
	Reason string
}

// Errors holds the answer of every cerrors code. A failed precondition is a 400
// and a stale etag, which providers report as Aborted, a 409; a provider names
// the reason where the API documents another status.
// https://cloud.google.com/apis/design/errors
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{
		Codes: map[cerrors.Code]Entry{
			cerrors.NotFound:           {http.StatusNotFound, codeNotFound, "notFound"},
			cerrors.AlreadyExists:      {http.StatusConflict, codeAlreadyExists, "alreadyExists"},
			cerrors.InvalidArgument:    {http.StatusBadRequest, codeInvalidArgument, "invalid"},
			cerrors.FailedPrecondition: {http.StatusBadRequest, codeFailedPrecondition, reasonFailedPrecondition},
			cerrors.PermissionDenied:   {http.StatusForbidden, codePermissionDenied, reasonForbidden},
			cerrors.Throttled:          {http.StatusTooManyRequests, codeResourceExhausted, reasonRateLimit},
			cerrors.Internal:           {http.StatusInternalServerError, codeInternal, "internalError"},
			cerrors.Unimplemented:      {http.StatusNotImplemented, codeUnimplemented, "notImplemented"},
			cerrors.ResourceExhausted:  {http.StatusTooManyRequests, codeResourceExhausted, reasonRateLimit},
			cerrors.Unavailable:        {http.StatusServiceUnavailable, codeUnavailable, "backendError"},
			cerrors.Unauthenticated:    {http.StatusUnauthorized, codeUnauthenticated, "authError"},
			cerrors.Aborted:            {http.StatusConflict, codeAborted, "aborted"},
		},
		Reasons: map[string]Entry{
			reasonIPSpaceExhausted: {http.StatusBadRequest, codeResourceExhausted, reasonIPSpaceExhausted},
			reasonConditionNotMet:  {http.StatusPreconditionFailed, codeFailedPrecondition, reasonConditionNotMet},
			reasonResourceInUse:    {http.StatusBadRequest, codeFailedPrecondition, reasonResourceInUse},
			reasonDatasetInUse:     {http.StatusBadRequest, codeFailedPrecondition, reasonDatasetInUse},
		},
	}
}

// WriteCErr maps a CloudEmu canonical error to the matching GCP HTTP status,
// google.rpc.Code and reason. The message is cerrors.Message(err), without
// the canonical code prefix.
func WriteCErr(w http.ResponseWriter, err error) { WriteCErrFrom(w, Errors(), err) }

// WriteCErrFrom is WriteCErr with the table of a service.
func WriteCErrFrom(w http.ResponseWriter, t wire.Table[Entry], err error) {
	writeEntry(w, t.Resolve(err), cerrors.Message(err))
}

// WriteCErrDetails is WriteCErr with details, google.rpc messages as Any JSON.
func WriteCErrDetails(w http.ResponseWriter, err error, details ...any) {
	writeEntry(w, Errors().Resolve(err), cerrors.Message(err), details...)
}

func writeEntry(w http.ResponseWriter, e Entry, msg string, details ...any) {
	if _, ok := w.(legacyWriter); ok {
		writeLegacyEntry(w, e, msg)
		return
	}

	wire.NoteError(w, e.Status, msg)
	WriteJSON(w, e.HTTP, errorEnvelope{
		Error: errorBody{
			Code:    e.HTTP,
			Message: msg,
			Status:  e.Status,
			Errors:  []errorDetail{{Message: msg, Reason: e.Reason}},
			Details: details,
		},
	})
}

// DecodeJSON reads a JSON request body into v. Returns false (and writes a
// 400) on decode error.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}

	return true
}

// SelfLink returns the canonical self-link for a GCP resource at the given
// scope. SDKs use this for polling and resource navigation.
func SelfLink(host, project, scope, scopeName, resourceType, name string) string {
	host = strings.TrimSuffix(host, "/")
	if scope == ScopeGlobal {
		return host + "/compute/v1/projects/" + project + "/global/" + resourceType + "/" + name
	}

	return host + "/compute/v1/projects/" + project + "/" + scope + "/" + scopeName + "/" + resourceType + "/" + name
}

// OperationUser is the principal reported as an operation's user. The
// emulator does not authenticate callers, so every operation carries this one.
const OperationUser = "cloudemu@example.com"

// Operation models the subset of GCP's compute#operation we need. Real ops
// are async; CloudEmu finishes them inside the call, so SDK clients that poll
// see completion on the first GET.
type Operation struct {
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	OperationType string `json:"operationType"`
	TargetID      string `json:"targetId,omitempty"`
	TargetLink    string `json:"targetLink,omitempty"`
	User          string `json:"user,omitempty"`
	Status        string `json:"status"`
	Progress      int    `json:"progress"`
	InsertTime    string `json:"insertTime"`
	StartTime     string `json:"startTime"`
	EndTime       string `json:"endTime"`
	SelfLink      string `json:"selfLink"`
	Zone          string `json:"zone,omitempty"`
	Region        string `json:"region,omitempty"`
}
