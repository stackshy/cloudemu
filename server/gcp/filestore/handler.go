// Package filestore implements the Google Cloud Filestore
// (file.googleapis.com/v1) instance control plane as a server.Handler. Real
// google.golang.org/api/file/v1 clients, gcloud, and the Terraform google
// provider (google_filestore_instance) pointed at this server manage Filestore
// instances end-to-end.
//
// Coverage (v1 REST, instance control plane):
//
//	POST   /v1/projects/{p}/locations/{l}/instances?instanceId={i}  : Create (LRO)
//	GET    /v1/projects/{p}/locations/{l}/instances/{i}             : Get
//	GET    /v1/projects/{p}/locations/{l}/instances                 : List
//	PATCH  /v1/projects/{p}/locations/{l}/instances/{i}?updateMask= : Update (LRO)
//	DELETE /v1/projects/{p}/locations/{l}/instances/{i}             : Delete (LRO)
//	POST   /v1/projects/{p}/locations/{l}/instances/{i}:restore     : Restore (LRO)
//
// Every mutating RPC returns a google.longrunning.Operation with done=true; a
// created instance is READY immediately, so an SDK or Terraform LRO wait
// terminates on the first poll. The provider records the operation and the
// shared lro.Handler answers the poll with OperationRenderer's messages.
//
// # Path collision with Memorystore (the make-or-break integration risk)
//
// Filestore and Memorystore for Redis are distinct real APIs on distinct hosts
// (file.googleapis.com vs redis.googleapis.com) that share the exact same path
// grammar: /v1/projects/{p}/locations/{l}/instances[/{i}]. CloudEmu collapses
// every GCP service onto one HTTP server, and a client pointed at it via a
// custom endpoint (option.WithEndpoint / *_custom_endpoint) sends the emulator's
// own host in the Host header, not the API host. So the two cannot be told
// apart by URL or Host alone.
//
// They are disambiguated by content and ownership, the pattern Spanner uses to
// coexist with Cloud SQL on /v1/projects/{p}/instances. Filestore registers
// BEFORE Memorystore and claims only genuinely-Filestore traffic, letting every
// Memorystore request fall through to it:
//
//   - Create POST: claimed only when the body carries a Filestore shape
//     (fileShares or networks). A Redis create body (memorySizeGb/redisConfigs,
//     no fileShares/networks) is not claimed.
//   - Item GET/PATCH/DELETE (.../instances/{i}): claimed only when the provider
//     owns the instance, so Redis instance traffic falls through. Only
//     Filestore has :restore, so that is always claimed.
//   - Bare LIST (.../instances): claimed only when the provider has an instance
//     in the addressed (project, location), so a pure-Memorystore project's LIST
//     falls through. A project holding both services' instances in one location
//     is the one documented ambiguity (Filestore wins); every other request is
//     unambiguous.
//
// Scope: the instance control plane only. Backups, snapshots, multishare and the
// NFS data plane are out of scope for this build (see BUILDOUT_BACKLOG.md).
package filestore

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	locationsSeg     = "locations"
	instancesSeg     = "instances"
	restoreVerb      = ":restore"
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	maxProbeBytes    = 1 << 20

	restCollection = 1 // [instances]           : the collection
	restItem       = 2 // [instances, {name}]   : a named item
)

// Handler serves file.googleapis.com v1 instance requests against the
// Filestore driver.
type Handler struct {
	fs driver.Filestore

	// shared turns on the rules for a server that also mounts Memorystore;
	// see shared.go.
	shared bool
}

// New returns a Filestore handler over fs.
func New(fs driver.Filestore) *Handler {
	return &Handler{fs: fs}
}

// route holds the parsed components of a Filestore v1 path.
type route struct {
	project  string
	location string
	name     string // instance id; empty for the collection
	restore  bool   // the :restore verb of an instance
}

// parent is the location's resource name.
func (rt route) parent() string { return "projects/" + rt.project + "/locations/" + rt.location }

// instance is the instance's resource name.
func (rt route) instance() string { return rt.parent() + "/instances/" + rt.name }

// parseRoute extracts the components of a Filestore v1 path. It recognizes only
// the instances of a location.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < minResourceParts || parts[0] != "projects" || parts[2] != locationsSeg {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3]}

	rest := parts[minResourceParts:]
	if len(rest) == 0 || rest[0] != instancesSeg {
		return route{}, false
	}

	switch len(rest) {
	case restCollection:
		return rt, true
	case restItem:
		rt.name, rt.restore = strings.CutSuffix(rest[1], restoreVerb)
		return rt, true
	default:
		return route{}, false
	}
}

// claims accepts only genuinely-Filestore traffic on the /v1/projects/{p}/
// locations/{l}/instances path it shares with Memorystore; see the package doc
// for the content/ownership disambiguation.
func (h *Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return false
	}

	if sharedpath.Yield(r, sharedpath.File, sharedpath.Redis, sharedpath.SecureSourceManager, sharedpath.DataFusion) {
		return false
	}

	if sharedpath.Is(r, sharedpath.File) || h.claimsShared(r, rt) {
		return true
	}

	// No other API on this path has the verb, so a missing instance is a
	// Filestore 404 too.
	if rt.restore {
		return true
	}

	// Item request: claim only when the provider owns the instance.
	if rt.name != "" {
		return h.fs.Owns(rt.instance())
	}

	// Collection request.
	switch r.Method {
	case http.MethodPost:
		return bodyLooksLikeFilestore(r)
	case http.MethodGet:
		return h.fs.OwnsAnyIn(rt.parent())
	default:
		return false
	}
}

// Routes declares the instances, shared with other services.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.Shared(instancesSeg).Choose(sharedpath.File, h.claims),
		sharedpath.LocationOperations().Choose(sharedpath.File, h.claims),
	})
}

// bodyLooksLikeFilestore reports whether a POST /instances body is a Filestore
// Instance (has fileShares or networks) rather than a Memorystore Redis
// Instance. It reads and restores the body so a fall-through to Memorystore
// still sees the full request.
func bodyLooksLikeFilestore(r *http.Request) bool {
	if r.Body == nil {
		return false
	}

	raw, err := wire.PeekBody(r, maxProbeBytes)

	if err != nil {
		return false
	}

	var probe struct {
		FileShares []any `json:"fileShares"`
		Networks   []any `json:"networks"`
	}

	if json.Unmarshal(raw, &probe) != nil {
		return false
	}

	return len(probe.FileShares) > 0 || len(probe.Networks) > 0
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Filestore path"))
		return
	}

	if rt.name == "" {
		switch r.Method {
		case http.MethodPost:
			h.createInstance(w, r, rt)
		case http.MethodGet:
			h.listInstances(w, r, rt)
		default:
			writeUnsupported(w)
		}

		return
	}

	if rt.restore {
		if r.Method != http.MethodPost {
			writeUnsupported(w)
			return
		}

		h.restoreInstance(w, r, rt)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getInstance(w, r, rt)
	case http.MethodPatch:
		h.patchInstance(w, r, rt)
	case http.MethodDelete:
		h.deleteInstance(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func writeUnsupported(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonBadRequest, "unsupported Filestore operation"))
}
