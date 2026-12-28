// Package certificatemanager implements the Google Certificate Manager control
// plane (certificatemanager.googleapis.com/v1) as a server.Handler. Real
// google.golang.org/api/certificatemanager/v1 clients, gcloud, and the Terraform
// google provider's google_certificate_manager_certificate,
// google_certificate_manager_certificate_map, and
// google_certificate_manager_dns_authorization resources hit this handler
// unchanged.
//
// Coverage (certificate + certificate-map + dns-authorization control plane):
//
//	POST   /v1/…/certificates?certificateId=            : CreateCertificate (LRO)
//	GET    /v1/…/certificates                           : ListCertificates
//	GET    /v1/…/certificates/{id}                      : GetCertificate
//	PATCH  /v1/…/certificates/{id}?updateMask=          : PatchCertificate (LRO)
//	DELETE /v1/…/certificates/{id}                      : DeleteCertificate (LRO)
//	POST   /v1/…/certificateMaps?certificateMapId=      : CreateCertificateMap (LRO)
//	…                                                    : Get/List/Patch/Delete (as above)
//	POST   /v1/…/dnsAuthorizations?dnsAuthorizationId=  : CreateDNSAuthorization (LRO)
//	…                                                    : Get/List/Patch/Delete (as above)
//	GET    /v1/…/operations/{op}                        : Operations.Get (shared poller)
//
// Every mutating RPC returns a google.longrunning.Operation with done=true and
// the resulting resource embedded in `response`, so an SDK or Terraform LRO wait
// terminates on the first poll instead of hanging.
//
// Location-scoped operations: Certificate Manager's operations live under
// /v1/projects/{p}/locations/{l}/operations, the same space the shared GCP LRO
// poller owns. This handler never claims them. The
// certificates/certificateMaps/dnsAuthorizations resource-type guard keeps
// this handler disjoint from every other /v1/projects/ handler (Composer's
// environments, Cloud Deploy's pipelines/ targets, Datastream's streams,
// Scheduler's jobs, …).
package certificatemanager

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
)

const (
	pathPrefix       = "/v1/projects/"
	projectsSeg      = "projects"
	locationsSeg     = "locations"
	certificatesColl = "certificates"
	certMapsColl     = "certificateMaps"
	dnsAuthsColl     = "dnsAuthorizations"
	mapEntriesColl   = "certificateMapEntries"
	mapEntryParts    = 4 // [certificateMaps, {map}, certificateMapEntries, {entry}]
	minResourceParts = 4 // [projects, {p}, locations, {l}]
	itemParts        = 2 // [resource, {name}]

	// minComputedFields is the extra map capacity reserved for the injected
	// computed output fields (name, createTime, updateTime).
	minComputedFields = 3

	certificateTypeURL = "type.googleapis.com/google.cloud.certificatemanager.v1.Certificate"
	certMapTypeURL     = "type.googleapis.com/google.cloud.certificatemanager.v1.CertificateMap"
	dnsAuthTypeURL     = "type.googleapis.com/google.cloud.certificatemanager.v1.DnsAuthorization"
	mapEntryTypeURL    = "type.googleapis.com/google.cloud.certificatemanager.v1.CertificateMapEntry"
)

// collection describes one Certificate Manager resource collection, binding its
// wire identity to the driver methods that back it. The three collections share
// every CRUD code path, differing only in these bound values and a small set of
// computed-field hooks.
type collection struct {
	seg     string // "certificates" | "certificateMaps" | "dnsAuthorizations"
	idParam string // "certificateId" | "certificateMapId" | "dnsAuthorizationId"
	typeURL string

	// validate rejects a create body that violates a collection invariant (a
	// certificate's managed/self_managed oneof). Nil where none applies.
	validate func(map[string]json.RawMessage) error
	// seed injects computed body values minted once at create so a later GET
	// reports them stably (a dnsAuthorization's dnsResourceRecord, a managed
	// certificate's state). Nil where none applies.
	seed func(map[string]json.RawMessage)
	// stripOutput removes write-only body values from a rendered resource (a
	// self-managed certificate's pemPrivateKey), matching the real API, which
	// stores but never echoes them. Nil where none applies.
	stripOutput func(map[string]json.RawMessage)

	create func(context.Context, *cmdriver.Config) (*cmdriver.Resource, *cmdriver.Operation, error)
	get    func(context.Context, route) (*cmdriver.Resource, error)
	list   listFunc
	patch  func(context.Context, *cmdriver.Config, []string) (*cmdriver.Resource, *cmdriver.Operation, error)
	del    func(context.Context, route) (*cmdriver.Operation, error)
}

// listFunc lists a collection's resources for a route.
type listFunc func(context.Context, route) ([]cmdriver.Resource, error)

// flat adapts the driver's flat (project, location, id) accessors of the three
// top-level collections to the route-based collection signature.
func flat[T any](fn func(context.Context, string, string, string) (T, error)) func(context.Context, route) (T, error) {
	return func(ctx context.Context, rt route) (T, error) { return fn(ctx, rt.project, rt.location, rt.name) }
}

// flatList is flat for the list accessors.
func flatList(
	fn func(context.Context, string, string) ([]cmdriver.Resource, error),
) func(context.Context, route) ([]cmdriver.Resource, error) {
	return func(ctx context.Context, rt route) ([]cmdriver.Resource, error) {
		return fn(ctx, rt.project, rt.location)
	}
}

// Handler serves certificatemanager.googleapis.com v1 requests against a
// CertificateManager driver.
type Handler struct {
	db cmdriver.CertificateManager
}

// New returns a Certificate Manager handler backed by db.
func New(db cmdriver.CertificateManager) *Handler { return &Handler{db: db} }

// collections binds the three resource collections to h's driver method values,
// keyed by their path segment.
func (h *Handler) collections() map[string]*collection {
	return map[string]*collection{
		certificatesColl: {
			seg: certificatesColl, idParam: "certificateId", typeURL: certificateTypeURL,
			validate: validateCertificate, seed: seedCertificate, stripOutput: stripCertificate,
			create: h.db.CreateCertificate, get: flat(h.db.GetCertificate), list: flatList(h.db.ListCertificates),
			patch: h.db.PatchCertificate, del: flat(h.db.DeleteCertificate),
		},
		certMapsColl: {
			seg: certMapsColl, idParam: "certificateMapId", typeURL: certMapTypeURL,
			create: h.db.CreateCertificateMap, get: flat(h.db.GetCertificateMap), list: flatList(h.db.ListCertificateMaps),
			patch: h.db.PatchCertificateMap, del: flat(h.db.DeleteCertificateMap),
		},
		mapEntriesColl: {
			seg: mapEntriesColl, idParam: "certificateMapEntryId", typeURL: mapEntryTypeURL,
			create: h.db.CreateCertificateMapEntry,
			get: func(ctx context.Context, rt route) (*cmdriver.Resource, error) {
				return h.db.GetCertificateMapEntry(ctx, rt.project, rt.location, rt.parent, rt.name)
			},
			list: func(ctx context.Context, rt route) ([]cmdriver.Resource, error) {
				return h.db.ListCertificateMapEntries(ctx, rt.project, rt.location, rt.parent)
			},
			patch: h.db.PatchCertificateMapEntry,
			del: func(ctx context.Context, rt route) (*cmdriver.Operation, error) {
				return h.db.DeleteCertificateMapEntry(ctx, rt.project, rt.location, rt.parent, rt.name)
			},
		},
		dnsAuthsColl: {
			seg: dnsAuthsColl, idParam: "dnsAuthorizationId", typeURL: dnsAuthTypeURL,
			seed:   seedDNSAuthorization,
			create: h.db.CreateDNSAuthorization, get: flat(h.db.GetDNSAuthorization), list: flatList(h.db.ListDNSAuthorizations),
			patch: h.db.PatchDNSAuthorization, del: flat(h.db.DeleteDNSAuthorization),
		},
	}
}

// route holds the parsed components of a Certificate Manager v1 path.
type route struct {
	project  string
	location string
	resource string // "certificates" | "certificateMaps" | "certificateMapEntries" | "dnsAuthorizations"
	parent   string // owning certificate map id, for certificateMapEntries
	name     string // resource id; empty for the collection
}

// parseRoute extracts the components of a Certificate Manager v1 path. It
// recognizes only the certificates, certificateMaps and dnsAuthorizations
// resources under a locations scope.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) < minResourceParts || parts[0] != projectsSeg || parts[2] != locationsSeg {
		return route{}, false
	}

	rest := parts[minResourceParts:]

	if len(rest) >= itemParts+1 {
		return parseEntryRoute(parts[1], parts[3], rest)
	}

	if len(rest) == 0 || len(rest) > itemParts || !knownResource(rest[0]) {
		return route{}, false
	}

	rt := route{project: parts[1], location: parts[3], resource: rest[0]}
	if len(rest) == itemParts {
		rt.name = rest[1]
	}

	return rt, true
}

// parseEntryRoute parses certificateMaps/{map}/certificateMapEntries[/{entry}].
func parseEntryRoute(project, location string, rest []string) (route, bool) {
	if len(rest) > mapEntryParts || rest[0] != certMapsColl || rest[2] != mapEntriesColl || rest[1] == "" {
		return route{}, false
	}

	rt := route{project: project, location: location, resource: mapEntriesColl, parent: rest[1]}
	if len(rest) == mapEntryParts {
		rt.name = rest[3]
	}

	return rt, true
}

// knownResource reports whether seg is a resource collection this handler
// serves.
func knownResource(seg string) bool {
	return seg == certificatesColl || seg == certMapsColl || seg == dnsAuthsColl
}

// nameFor builds the full resource name of a rendered resource of collection c.
func (c *collection) nameFor(r *cmdriver.Resource) string {
	if c.seg == mapEntriesColl {
		return resourceName(certMapsColl+"/"+r.Parent+"/"+mapEntriesColl, r.Project, r.Location, r.ID)
	}

	return resourceName(c.seg, r.Project, r.Location, r.ID)
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "certificatemanager"

// claims accepts /v1/projects/{p}/locations/{l}/{certificates|certificateMaps|
// dnsAuthorizations}[/…] paths. The resource-segment guard keeps it disjoint
// from the other /v1/projects/ handlers. The shared poller (server/gcp/lro)
// serves the operations.
func (*Handler) claims(r *http.Request) bool {
	_, ok := parseRoute(r.URL.Path)

	return ok
}

// Routes declares the certificate resources.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform,
		append(sharedpath.LocationRoutes(serviceLabel, h.claims, certificatesColl, certMapsColl, dnsAuthsColl),
			sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
		))
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Certificate Manager path"))
		return
	}

	col := h.collections()[rt.resource]
	if col == nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unsupported resource: "+rt.resource))
		return
	}

	if rt.name == "" {
		h.serveCollection(w, r, rt, col)
		return
	}

	h.serveItem(w, r, rt, col)
}

// serveCollection dispatches collection-level requests (create, list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	switch r.Method {
	case http.MethodPost:
		h.createResource(w, r, rt, col)
	case http.MethodGet:
		h.listResources(w, r, rt, col)
	default:
		writeMethodNotAllowed(w)
	}
}

// serveItem dispatches item-level requests (get, patch, delete).
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, rt route, col *collection) {
	switch r.Method {
	case http.MethodGet:
		h.getResource(w, r, rt, col)
	case http.MethodPatch:
		h.patchResource(w, r, rt, col)
	case http.MethodDelete:
		h.deleteResource(w, r, rt, col)
	default:
		writeMethodNotAllowed(w)
	}
}

// resourceName builds the full resource name for a collection.
func resourceName(coll, project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + coll + "/" + id
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
}
