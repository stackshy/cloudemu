// Package clouddns implements the Cloud DNS (dns.googleapis.com) v1 REST API
// as a server.Handler. Real google.golang.org/api/dns/v1 clients pointed at
// this server CRUD managed zones, apply record changes, and list record sets
// end-to-end against the shared dns driver.
//
// Cloud DNS addresses managed zones by their user-assigned name in the URL
// (…/managedZones/{name}), while the dns driver keys zones on a generated
// zone-<uuid> id. The handler resolves the SDK-facing name to the driver id
// via a ListZones scan (resolveZoneID) so callers never see the internal id.
//
// Coverage (v1 REST):
//
//	POST   /dns/v1/projects/{p}/managedZones                        : Create zone
//	GET    /dns/v1/projects/{p}/managedZones/{z}                    : Get zone
//	GET    /dns/v1/projects/{p}/managedZones                        : List zones
//	DELETE /dns/v1/projects/{p}/managedZones/{z}                    : Delete zone
//	POST   /dns/v1/projects/{p}/managedZones/{z}/changes           : Apply record additions/deletions
//	GET    /dns/v1/projects/{p}/managedZones/{z}/rrsets            : List record sets
//	POST   /dns/v1/projects/{p}/managedZones/{z}/rrsets            : Create one record set
//	GET|PATCH|DELETE .../rrsets/{name}/{type}                      : One record set
//	GET    .../managedZones/{z}/operations[/{id}]                  : Zone operations
//	GET    .../managedZones/{z}/dnsKeys[/{id}]                     : DNSSEC keys
//	*      /dns/v1/projects/{p}/policies[/{n}]                     : Policies
//	*      /dns/v1/projects/{p}/responsePolicies[/{n}[/rules[/{r}]]] : Response policies and rules
//	GET    /dns/v1/projects/{p}                                    : Project and quota
package clouddns

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	pathPrefix      = "/dns/v1/projects/"
	managedZonesSeg = "managedZones"
	changesSeg      = "changes"
	rrsetsSeg       = "rrsets"
	operationsSeg   = "operations"
	dnsKeysSeg      = "dnsKeys"

	policiesSeg         = "policies"
	responsePoliciesSeg = "responsePolicies"
	rulesSeg            = "rules"
)

// Path-tail segment counts after the [projects, {p}, managedZones] head.
const (
	minZonesCollectionParts = 3 // [projects, {p}, managedZones]
	restZoneResource        = 1 // [{zone}]
	restZoneSubCollection   = 2 // [{zone}, changes|rrsets]
	restZoneSubResource     = 3 // [{zone}, changes, {changeId}]
)

// Handler serves dns.googleapis.com v1 requests against a dns driver.
type Handler struct {
	dns dnsdriver.DNS
	// opSeq numbers managed-zone Operations (patch/update). It is independent of
	// per-zone change ids, which are sequential within a zone's change log.
	opSeq atomic.Uint64

	// changes records applied changes per driver zone id so changes.list/get can
	// replay them. Cloud DNS keeps this change log itself; the dns driver models
	// only the end state, so the wire layer owns it. Change ids are the change's
	// index within this per-zone log. Guarded by mu.
	mu      sync.Mutex
	changes map[string][]changeJSON

	// applyMu serializes changes.create's validate-then-apply span and
	// managedZones.delete's empty-check-then-delete span, both against
	// concurrent callers and against each other. The dns driver has no
	// multi-key transaction primitive, so Changes.create's atomic
	// all-or-nothing semantics, and delete's refusal on a non-empty zone,
	// only hold if no other wire-layer mutation can land in the window between
	// a handler's validation read and its apply. Distinct from mu, which only
	// guards the change-log slice: holding this lock across a call that
	// (via recordChange) also takes mu would self-deadlock.
	applyMu sync.Mutex

	iam gcpiam.Store
}

// New returns a Cloud DNS handler backed by d.
func New(d dnsdriver.DNS) *Handler {
	return &Handler{dns: d, changes: make(map[string][]changeJSON), iam: resourceiam.New()}
}

// SetIAMStore makes the handler keep managed zone policies in s, the store
// shared with the other GCP handlers.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// zoneResource is the IAM resource name of the route's managed zone.
func zoneResource(rt *route) string {
	return "projects/" + rt.project + "/managedZones/" + rt.zone
}

type route struct {
	project  string
	zone     string // managed zone name; empty for the collection
	sub      string // "changes", "rrsets", "operations" or "dnsKeys"; empty for a bare zone
	changeID string // change/operation/key id; set for [{zone}, {sub}, {id}]
	rrName   string // rrset name; set for [{zone}, rrsets, {name}, {type}]
	rrType   string

	// coll is the project-level collection: managedZones, policies or
	// responsePolicies; empty for the project resource itself.
	coll     string
	item     string // policy or response policy name
	rules    bool   // [responsePolicies, {item}, rules]
	ruleName string
}

// Path-tail segment counts for the policy collections, after [projects, {p}].
const (
	projectParts        = 2 // [projects, {p}]
	collParts           = 3 // [projects, {p}, {coll}]
	itemParts           = 4 // [projects, {p}, {coll}, {item}]
	rulesParts          = 5 // [projects, {p}, responsePolicies, {item}, rules]
	ruleItemParts       = 6 // [projects, {p}, responsePolicies, {item}, rules, {rule}]
	restZoneRRSetByName = 4 // [{zone}, rrsets, {name}, {type}]
)

// parseRoute extracts the components of a Cloud DNS v1 path.
func parseRoute(urlPath string) (route, bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) {
		return route{}, false
	}

	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(urlPath, "/dns/v1/"), "/"), "/")
	if len(parts) < projectParts || parts[0] != "projects" || parts[1] == "" {
		return route{}, false
	}

	rt := route{project: parts[1]}
	if len(parts) == projectParts {
		return rt, true
	}

	rt.coll = parts[2]

	switch rt.coll {
	case managedZonesSeg:
		ok := parseZoneRoute(&rt, parts[collParts:])
		return rt, ok
	case policiesSeg:
		return rt, len(parts) <= itemParts && setItem(&rt, parts)
	case responsePoliciesSeg:
		ok := parseResponsePolicyRoute(&rt, parts)
		return rt, ok
	default:
		return route{}, false
	}
}

func setItem(rt *route, parts []string) bool {
	if len(parts) >= itemParts {
		rt.item = parts[3]
	}

	return true
}

func parseResponsePolicyRoute(rt *route, parts []string) bool {
	if len(parts) > ruleItemParts {
		return false
	}

	setItem(rt, parts)

	if len(parts) >= rulesParts {
		if parts[4] != rulesSeg {
			return false
		}

		rt.rules = true
	}

	if len(parts) == ruleItemParts {
		rt.ruleName = parts[5]
	}

	return true
}

func parseZoneRoute(rt *route, rest []string) bool {
	switch len(rest) {
	case 0:
	case restZoneResource:
		rt.zone = rest[0]
	case restZoneSubCollection:
		rt.zone, rt.sub = rest[0], rest[1]
	case restZoneSubResource:
		rt.zone, rt.sub, rt.changeID = rest[0], rest[1], rest[2]
	case restZoneRRSetByName:
		if rest[1] != rrsetsSeg {
			return false
		}

		rt.zone, rt.sub, rt.rrName, rt.rrType = rest[0], rest[1], rest[2], rest[3]
	default:
		return false
	}

	return true
}

// Matches claims /dns/v1/projects/{p}/managedZones[...] paths, a distinct URL
// space from the /v1/projects/ family (Firestore, IAM, Secret Manager, …), so
// registration order relative to them is unconstrained. Registered before the
// GCS fallback for consistency with the other GCP handlers.
func (*Handler) Matches(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	return ok && rt.project != ""
}

// ServeHTTP routes on the parsed path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Cloud DNS path")
		return
	}

	if rt.coll != managedZonesSeg {
		h.serveProjectLevel(w, r, &rt)
		return
	}

	h.serveManagedZones(w, r, &rt)
}

// serveProjectLevel dispatches the project resource and the policy collections.
func (h *Handler) serveProjectLevel(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.coll {
	case policiesSeg:
		h.servePolicies(w, r, rt)
	case responsePoliciesSeg:
		h.serveResponsePolicies(w, r, rt)
	default:
		h.serveProject(w, r, rt)
	}
}

// serveManagedZones dispatches everything under /managedZones.
func (h *Handler) serveManagedZones(w http.ResponseWriter, r *http.Request, rt *route) {
	switch {
	case rt.zone == "":
		h.serveZoneCollection(w, r, rt)
	case rt.sub == changesSeg:
		h.serveChanges(w, r, rt)
	case rt.sub == rrsetsSeg:
		h.serveRRSets(w, r, rt)
	case rt.sub == operationsSeg:
		h.serveZoneOperations(w, r, rt)
	case rt.sub == dnsKeysSeg:
		h.serveDNSKeys(w, r, rt)
	case rt.sub == "":
		h.serveZone(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveZoneCollection dispatches /managedZones collection requests.
func (h *Handler) serveZoneCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPost:
		h.createZone(w, r, rt)
	case http.MethodGet:
		h.listZones(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveZone dispatches /managedZones/{z} resource requests.
func (h *Handler) serveZone(w http.ResponseWriter, r *http.Request, rt *route) {
	if zone, verb := gcpiam.SplitVerb(rt.zone); verb != "" {
		rt.zone = zone
		if _, err := h.resolveZoneID(r.Context(), rt.project, rt.zone); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcpiam.Serve(w, r, verb, zoneResource(rt), h.iam)

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getZone(w, r, rt)
	case http.MethodDelete:
		h.deleteZone(w, r, rt)
	case http.MethodPatch, http.MethodPut:
		h.patchZone(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveChanges dispatches /managedZones/{z}/changes[/{changeId}] requests.
func (h *Handler) serveChanges(w http.ResponseWriter, r *http.Request, rt *route) {
	switch {
	case rt.changeID != "":
		if r.Method != http.MethodGet {
			writeUnsupported(w)
			return
		}

		h.getChange(w, r, rt)
	case r.Method == http.MethodPost:
		h.createChange(w, r, rt)
	case r.Method == http.MethodGet:
		h.listChanges(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveRRSets dispatches /managedZones/{z}/rrsets requests.
func (h *Handler) serveRRSets(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.rrName != "" {
		h.serveRRSet(w, r, rt)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.listRRSets(w, r, rt)
	case http.MethodPost:
		h.createRRSet(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// extras returns the driver's GCP-only surface, or writes a 501 when the
// backing driver does not provide it.
func (h *Handler) extras(w http.ResponseWriter) (dnsdriver.GCPExtras, bool) {
	x, ok := h.dns.(dnsdriver.GCPExtras)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "the backing DNS driver does not support this Cloud DNS API")
	}

	return x, ok
}

func writeUnsupported(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusBadRequest, "badRequest", "unsupported Cloud DNS operation")
}

// decodeWithPresence decodes the body into v and also into a generic map so a
// patch can tell an absent field from a zero-valued one.
func decodeWithPresence(w http.ResponseWriter, r *http.Request, v any) (map[string]any, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, gcprest.MaxBodyBytes))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, false
	}

	if len(body) == 0 {
		body = []byte("{}")
	}

	raw := map[string]any{}

	if err = json.Unmarshal(body, v); err == nil {
		err = json.Unmarshal(body, &raw)
	}

	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", err.Error())
		return nil, false
	}

	return raw, true
}

// crudOps is one resource kind's handlers, picked by method and by whether the
// path names an item.
type crudOps struct {
	create, list, get, remove, change func(http.ResponseWriter, *http.Request)
}

func (c *crudOps) serve(w http.ResponseWriter, r *http.Request, hasItem bool) {
	fn := c.pick(r.Method, hasItem)
	if fn == nil {
		writeUnsupported(w)
		return
	}

	fn(w, r)
}

func (c *crudOps) pick(method string, hasItem bool) func(http.ResponseWriter, *http.Request) {
	if !hasItem {
		switch method {
		case http.MethodPost:
			return c.create
		case http.MethodGet:
			return c.list
		}

		return nil
	}

	switch method {
	case http.MethodGet:
		return c.get
	case http.MethodDelete:
		return c.remove
	case http.MethodPatch, http.MethodPut:
		return c.change
	}

	return nil
}

// writePage writes one page of a list response: it paginates all, converts the
// page's items with conv and hands them to write along with the next token.
func writePage[T, J any](w http.ResponseWriter, r *http.Request, all []T, conv func(*T) J, write func([]J, string)) {
	page, next, ok := paginate(w, r, len(all))
	if !ok {
		return
	}

	out := make([]J, 0, page.end-page.start)
	for i := page.start; i < page.end; i++ {
		out = append(out, conv(&all[i]))
	}

	write(out, next)
}
