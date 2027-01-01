// Package workrequest provides OCI's asynchronous work request envelope.
//
// Real OCI returns 202 with an opc-work-request-id from most mutating calls,
// and SDK waiters poll GET /{version}/workRequests/{id} until the status is
// terminal. Each service publishes that endpoint under its own API version
// prefix (Object Storage, which has none, at the root); CloudEmu collapses every
// service onto one HTTP server, so this handler answers them all uniformly.
// workRequests is only recognized at that anchored position: elsewhere in a path
// it is user data, such as an object key or a bucket name.
//
// The records are the provider's: its operation stage keeps one for every call
// real OCI runs asynchronously, already finished, and this handler renders it.
package workrequest

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	segment = "workRequests"

	// nosqlVersion is the API version of NoSQL, whose SDK reads the lists of
	// work requests from a collection. The other services served here send a
	// bare array.
	// https://docs.oracle.com/en-us/iaas/api/#/en/nosql-database/20190828/WorkRequestCollection
	nosqlVersion = "20190828"
)

// Handler serves work request polls for every OCI service.
type Handler struct{ operations opdriver.Operations }

// NewHandler returns the work request handler that reads operations.
func NewHandler(operations opdriver.Operations) *Handler { return &Handler{operations: operations} }

// routeService is the OCI service the work request routes belong to.
const routeService = "workrequests"

// Routes declares the work request polls: GET on /workRequests[/{id}[/{sub}]],
// bare or under a date-style API version.
func (*Handler) Routes() []server.Route {
	get := []string{http.MethodGet}

	return server.WithCodec(ocirest.OCI, []server.Route{
		{Service: routeService, Match: server.Match{Template: "/" + segment + "/{id?}/{sub?}", Methods: get}},
		{
			Service: routeService,
			Match:   server.Match{Template: "/{version}/" + segment + "/{id?}/{sub?}", Methods: get},
			Owns:    versioned,
		},
	})
}

// versioned reports whether the path starts with a date-style API version.
func versioned(r *http.Request) bool {
	version, _, _ := strings.Cut(strings.Trim(r.URL.Path, "/"), "/")

	return isAPIVersion(version)
}

// ServeHTTP answers a single work request, its sub-collections, or a list.
//
// The malformed-path branch is unreachable through server.Server, which calls
// the routes first, but ServeHTTP is exported and stays correct when mounted on a
// plain mux.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, sub, ok := parse(r.URL.Path)
	if !ok {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "malformed work request path"))
		return
	}

	if id == "" {
		// ListWorkRequests requires compartmentId in real OCI.
		compartmentID, given := ocirest.RequireCompartmentID(w, r)
		if !given {
			return
		}

		h.list(w, r, compartmentID)

		return
	}

	op, err := opdriver.WorkRequest(r.Context(), h.operations, id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	// SDK waiters read the sub-collections after a terminal status. Nothing
	// writes logs.
	switch sub {
	case "errors":
		ocirest.WriteJSON(w, r, http.StatusOK, listBody(r, ocirest.WorkRequestErrors(op)))
	case "logs":
		ocirest.WriteJSON(w, r, http.StatusOK, listBody(r, []any{}))
	default:
		ocirest.WriteJSON(w, r, http.StatusOK, ocirest.WorkRequest(op))
	}
}

// list answers a page of the work requests of one compartment, oldest first,
// narrowed to one resource when the query names a resourceId.
func (h *Handler) list(w http.ResponseWriter, r *http.Request, compartmentID string) {
	ops, err := h.operations.ListOperations(r.Context(), compartmentID, opdriver.Filter{
		Kind: opdriver.KindWorkRequest,
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ops = forResource(ops, r.URL.Query().Get("resourceId"))

	page, ok := ocirest.Paginate(w, r, ops, "is not a page token this listing issued")
	if !ok {
		return
	}

	out := make([]ocirest.WorkRequestBody, 0, len(page))
	for i := range page {
		out = append(out, ocirest.WorkRequest(&page[i]))
	}

	ocirest.WriteJSON(w, r, http.StatusOK, listBody(r, out))
}

// listBody shapes a list the way the service of the request's version sends it.
func listBody(r *http.Request, items any) any {
	if version, _, _ := strings.Cut(strings.Trim(r.URL.Path, "/"), "/"); version == nosqlVersion {
		return map[string]any{"items": items}
	}

	return items
}

// forResource keeps the work requests that name resourceID. An OCI work
// request stores only its first resource in Target, so every resource id is
// checked. An empty resourceID keeps the whole list.
func forResource(ops []opdriver.Operation, resourceID string) []opdriver.Operation {
	if resourceID == "" {
		return ops
	}

	kept := ops[:0]

	for i := range ops {
		if namesResource(&ops[i], resourceID) {
			kept = append(kept, ops[i])
		}
	}

	return kept
}

// namesResource reports whether op worked on resourceID.
func namesResource(op *opdriver.Operation, resourceID string) bool {
	if op.Target == resourceID {
		return true
	}

	for _, resource := range op.Resources {
		if resource.ID == resourceID {
			return true
		}
	}

	return false
}

// parse splits /{version}/workRequests[/{id}[/{sub}]], or the unversioned
// /workRequests[/…] Object Storage uses. The segment must sit directly after a
// date-style version, or lead the path, so a workRequests object key or bucket
// under /n/… is never claimed.
func parse(urlPath string) (id, sub string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	switch {
	case parts[0] == segment:
		parts = parts[1:]
	case len(parts) > 1 && isAPIVersion(parts[0]) && parts[1] == segment:
		parts = parts[2:]
	default:
		return "", "", false
	}

	switch len(parts) {
	case 0:
		return "", "", true
	case 1:
		return parts[0], "", true
	case 2: //nolint:mnd // an id plus one sub-collection segment
		return parts[0], parts[1], true
	default:
		return "", "", false
	}
}

// isAPIVersion reports whether s is an OCI date-style API version, YYYYMMDD.
func isAPIVersion(s string) bool {
	if len(s) != len("20160918") {
		return false
	}

	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}

	return true
}
