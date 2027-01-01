// Package azurearm provides shared HTTP wire-format helpers for Azure
// Resource Manager (ARM) JSON REST handlers.
//
// ARM URLs share a common shape:
//
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{provider}/{type}/{name}
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{provider}/{type}
//	/subscriptions/{sub}/providers/{provider}/{type}
//
// and an `api-version` query parameter is always present. Real ARM responses
// are JSON; errors carry an `error.code` / `error.message` envelope.
package azurearm

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// ContentType is the JSON content type used by all ARM responses.
const ContentType = "application/json"

// MaxBodyBytes caps incoming JSON request bodies. Real ARM PUT requests for a
// VM are ~3 KB; 1 MiB is plenty of headroom.
const MaxBodyBytes = 1 << 20

// indexPostSubscription is the part index just past /subscriptions/{sub}.
const indexPostSubscription = 2

// pairLen is the number of path segments consumed by a {key}/{value} pair
// such as resourceGroups/{rg}.
const pairLen = 2

// ResourcePath is a parsed ARM URL path. Fields are empty when not present in
// the path (e.g., a subscription-scoped list has no ResourceGroup).
type ResourcePath struct {
	Subscription      string
	ResourceGroup     string
	Provider          string // e.g. "Microsoft.Compute"
	ResourceType      string // e.g. "virtualMachines" or "locations"
	ResourceName      string // empty for collection paths
	SubResource       string // e.g. "start", "powerOff", "operationStatuses"
	SubResourceName   string // e.g. operation GUID for .../operationStatuses/{id}
	SubResourceAction string // e.g. "failover" for .../failoverGroups/{name}/failover
	// Depth is the number of segments after {type}: 1 is {type}/{name}, 2 is
	// .../{child}, 3 is .../{child}/{childName}, and so on. Zero for a
	// collection path and for hand-built literals, so guards compare with
	// Depth > max and never route on Depth == n.
	Depth int
	// Rest is the "/"-joined segments after SubResourceAction, which ParsePath
	// used to drop.
	Rest string
}

// ParsePath extracts the ARM path components from urlPath. Returns ok=false
// when the path doesn't look like an ARM resource URL.
//
// Recognized shapes:
//
//	/subscriptions/{sub}
//	/subscriptions/{sub}/resourceGroups/{rg}
//	/subscriptions/{sub}/providers/{prov}/{type}
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{prov}/{type}
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{prov}/{type}/{name}
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{prov}/{type}/{name}/{subResource}
func ParsePath(urlPath string) (ResourcePath, bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	// Azure counts an empty segment such as the double slash in
	// .../providers/Microsoft.Compute//availabilitySets/x as one separator and
	// reads the resource, so empty segments are dropped before parsing.
	parts = deleteEmpty(parts)
	if len(parts) < 2 || parts[0] != "subscriptions" {
		return ResourcePath{}, false
	}

	rp := ResourcePath{Subscription: parts[1]}

	i := parseResourceGroup(parts, indexPostSubscription, &rp)
	if i >= len(parts) || parts[i] != "providers" {
		return rp, true
	}

	if i+2 >= len(parts) {
		return ResourcePath{}, false
	}

	rp.Provider = parts[i+1]
	rp.ResourceType = parts[i+2]
	i += 3
	rp.Depth = len(parts) - i

	parseTrailing(parts, i, &rp)

	return rp, true
}

// deleteEmpty returns parts without empty segments, in place.
func deleteEmpty(parts []string) []string {
	return slices.DeleteFunc(parts, func(p string) bool { return p == "" })
}

// parseResourceGroup advances past an optional resourceGroups/{rg} pair and
// records the group on rp. Returns the next index to inspect. The keyword match
// is case-insensitive: armdns emits "resourceGroups" while other SDKs (e.g.
// armoperationalinsights) emit the lowercase "resourcegroups".
func parseResourceGroup(parts []string, i int, rp *ResourcePath) int {
	if i >= len(parts) || !strings.EqualFold(parts[i], "resourceGroups") {
		return i
	}

	if i+1 >= len(parts) {
		return i
	}

	rp.ResourceGroup = parts[i+1]

	return i + pairLen
}

// parseTrailing records {name}, {subResource}, {subResourceName} and a final
// {subResourceAction} segment if present. The last two let us model paths like
// .../locations/{loc}/operationStatuses/{id} and
// .../failoverGroups/{name}/failover, where the action verb must be preserved
// to distinguish e.g. planned failover from forceFailoverAllowDataLoss.
func parseTrailing(parts []string, i int, rp *ResourcePath) {
	if i < len(parts) {
		rp.ResourceName = parts[i]
		i++
	}

	if i < len(parts) {
		rp.SubResource = parts[i]
		i++
	}

	if i < len(parts) {
		rp.SubResourceName = parts[i]
		i++
	}

	if i < len(parts) {
		rp.SubResourceAction = parts[i]
		i++
	}

	if i < len(parts) {
		rp.Rest = strings.Join(parts[i:], "/")
	}
}

// WriteJSON writes v as a JSON response with status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // best-effort response
}

// errorEnvelope is the ARM error response shape.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError writes the answer e as an ARM JSON error.
func WriteError(w http.ResponseWriter, e Entry, msg string) {
	wire.NoteError(w, e.Code, msg)
	WriteJSON(w, e.Status, errorEnvelope{Error: errorBody{Code: e.Code, Message: msg}})
}

// WriteParentNotFound writes the ARM 404 ParentResourceNotFound response real
// Azure returns when a child resource (e.g. a database under a server) is
// created while its parent does not exist.
func WriteParentNotFound(w http.ResponseWriter, err error) {
	WriteCErr(w, wire.WithReason(err, ReasonParentResourceNotFound))
}

// Entry is how ARM answers one error: the HTTP status, the error code, and
// whether the answer tells the client when to try again.
type Entry struct {
	Status     int
	Code       string
	RetryAfter bool
}

// ARM codes that answer more than one error.
const (
	codeInvalidParameter   = "InvalidParameter"
	codePreconditionFailed = "PreconditionFailed"
	codeLinkedAuthFailed   = "LinkedAuthorizationFailed"
	codeNoSubscription     = "SubscriptionNotFound"
	codeGroupBeingDeleted  = "ResourceGroupBeingDeleted"
	codeGroupBeingMoved    = "ResourcesBeingMoved"
)

// The reasons the Resource Manager refuses a request for before its resource
// provider sees it. Each is the ARM code itself.
const (
	ReasonScopeLocked           = "ScopeLocked"
	ReasonMissingAPIVersion     = "MissingApiVersionParameter"
	ReasonInvalidAPIVersion     = "InvalidApiVersionParameter"
	ReasonResourceGroupNotFound = "ResourceGroupNotFound"
	ReasonNotRegistered         = "MissingSubscriptionRegistration"
)

// Errors holds the ARM answer of every cerrors code. A service replaces the
// codes its resource provider documents.
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/troubleshooting/common-deployment-errors
func Errors() wire.Table[Entry] {
	return providerReasons().With(wire.Table[Entry]{
		Codes: map[cerrors.Code]Entry{
			cerrors.NotFound:           {Status: http.StatusNotFound, Code: "ResourceNotFound"},
			cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: codeConflict},
			cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: codeInvalidParameter},
			cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: codeConflict},
			cerrors.PermissionDenied:   {Status: http.StatusForbidden, Code: "AuthorizationFailed"},
			cerrors.Throttled:          {Status: http.StatusTooManyRequests, Code: "TooManyRequests", RetryAfter: true},
			cerrors.Internal:           {Status: http.StatusInternalServerError, Code: "InternalError"},
			cerrors.Unimplemented:      {Status: http.StatusNotImplemented, Code: codeNotImplemented},
			// e.g. a subnet with no free private IP.
			cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Code: codeInvalidParameter},
			cerrors.Unavailable:       {Status: http.StatusServiceUnavailable, Code: "ServiceUnavailable"},
			cerrors.Unauthenticated:   {Status: http.StatusUnauthorized, Code: "InvalidAuthenticationToken"},
			cerrors.Aborted:           {Status: http.StatusPreconditionFailed, Code: codePreconditionFailed},
		},
		Reasons: map[string]Entry{
			codeLinkedAuthFailed:        {Status: http.StatusForbidden, Code: codeLinkedAuthFailed},
			ReasonScopeLocked:           {Status: http.StatusConflict, Code: ReasonScopeLocked},
			ReasonMissingAPIVersion:     {Status: http.StatusBadRequest, Code: ReasonMissingAPIVersion},
			ReasonInvalidAPIVersion:     {Status: http.StatusBadRequest, Code: ReasonInvalidAPIVersion},
			ReasonResourceGroupNotFound: {Status: http.StatusNotFound, Code: ReasonResourceGroupNotFound},
			ReasonNotRegistered:         {Status: http.StatusConflict, Code: ReasonNotRegistered},
			codeGroupBeingDeleted:       {Status: http.StatusConflict, Code: codeGroupBeingDeleted},
			codeGroupBeingMoved:         {Status: http.StatusConflict, Code: codeGroupBeingMoved},
			codeNoSubscription:          {Status: http.StatusNotFound, Code: codeNoSubscription},
		},
	})
}

// throttleRetryAfter is the wait, in seconds, a throttled client is told.
const throttleRetryAfter = "1"

// WriteCErr maps a CloudEmu canonical error to the matching ARM HTTP status
// and code. Used by handlers so error mapping is consistent across services.
func WriteCErr(w http.ResponseWriter, err error) {
	WriteCErrFrom(w, Errors(), err)
}

// WriteCErrFrom is WriteCErr with the answers of errs: Errors with the
// overrides of one service.
func WriteCErrFrom(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	if e.RetryAfter {
		w.Header().Set(retryAfterHeader, throttleRetryAfter)
	}

	WriteError(w, e, cerrors.Message(err))
}

// DecodeJSON reads a JSON request body into v. Returns false (and writes a
// 400) on decode error.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return DecodeJSONFor(w, r, v, func() bool { return true })
}

// DecodeJSONFor is DecodeJSON for an operation on a resource that must exist.
// Azure answers 404 for a missing resource whatever the body holds, so on a
// decode error exists runs first: it reports whether the resource is there, and
// writes the answer when it is not.
func DecodeJSONFor(w http.ResponseWriter, r *http.Request, v any, exists func() bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if !exists() {
			return false
		}

		WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, ReasonInvalidRequestContent, err.Error()))
		return false
	}

	return true
}

// BuildResourceID constructs an ARM resource ID for the given path components.
// Used in response bodies so SDKs receive properly-shaped IDs.
func BuildResourceID(subscription, resourceGroup, provider, resourceType, name string) string {
	return "/subscriptions/" + subscription +
		"/resourceGroups/" + resourceGroup +
		"/providers/" + provider +
		"/" + resourceType +
		"/" + name
}

// ETag returns a deterministic GUID-shaped etag derived from parts, so a
// resource's etag is stable across reads yet distinct per resource. Azure
// etags are opaque tokens SDKs only compare for equality (If-Match /
// If-None-Match concurrency), so a stable synthetic value round-trips
// correctly without a real version counter.
func ETag(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "/")))

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// WeakETag wraps a deterministic ETag in the weak-validator form (W/"...") that
// the real ARM API emits for Microsoft.Network resources (VNets, NSGs, subnets,
// load balancers and their child rules/probes/pools).
func WeakETag(parts ...string) string {
	return `W/"` + ETag(parts...) + `"`
}
