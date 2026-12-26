// Package spanner implements the Google Cloud Spanner admin REST API
// (spanner.googleapis.com/v1) as a server.Handler. Real
// google.golang.org/api/spanner/v1 admin clients, gcloud, and the Terraform
// google provider configured with a custom endpoint (option.WithEndpoint /
// spanner_custom_endpoint) hit this handler unchanged.
//
// Coverage (admin control plane only; paths below /v1/projects/{p}):
//
//	instanceConfigs[/{c}]                         : list, get
//	instances[/{i}]                               : create, list, get, patch, delete
//	instances/{i}/databases[/{d}]                 : create, list, get, patch, drop
//	instances/{i}/databases:restore               : restore from a backup
//	instances/{i}/databases/{d}/ddl               : get, update
//	instances/{i}/databases/{d}/databaseRoles     : list
//	instances/{i}/backups[/{b}], backups:copy     : create, list, get, patch, delete, copy
//	.../operations[/{op}]                         : list, get
//	instances/{i}/{databaseOperations,backupOperations} : list
//
// Sessions and the rest of the data plane answer 501. Every mutating RPC that is
// a long-running operation returns it already done, so an SDK or Terraform wait
// terminates on the first poll.
//
// Path collision with Cloud SQL: Spanner shares the /v1/projects/{p}/instances
// URL space with Cloud SQL (both real services live on the same collapsed host).
// Matches keeps the two disjoint by content, not URL alone. A create POST is
// claimed only when its body carries the Spanner CreateInstanceRequest shape
// ({instanceId, instance}); an item/sub-resource request is claimed only when
// this Spanner store owns the instance (the state-aware pattern GKE uses for its
// operations). The one path that cannot be told apart by content is the bare
// GET /v1/projects/{p}/instances list, which Spanner claims. Cloud SQL's
// Terraform/gcloud traffic uses the /sql/v1beta4 and bare /projects prefixes and
// is unaffected; only a raw sqladmin/v1 SDK client's ListInstances is superseded
// on a server that also runs Spanner.
package spanner

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

const (
	pathPrefix   = "/v1/projects/"
	maxBodyBytes = 1 << 20

	segInstances        = "instances"
	segInstanceConfigs  = "instanceConfigs"
	segConfigOperations = "instanceConfigOperations"
	segDatabases        = "databases"
	segDatabasesRestore = "databases:restore"
	segOperations       = "operations"
	segDatabaseOps      = "databaseOperations"
	segBackupOps        = "backupOperations"
	segPartitionOps     = "instancePartitionOperations"
	segDdl              = "ddl"
	segRoles            = "databaseRoles"
	segSessions         = "sessions"
	segBackups          = "backups"
	segBackupsCopy      = "backups:copy"

	// Path-segment counts below the /v1/projects/ prefix.
	partsCollection = 2 // {p}/instances
	partsItem       = 3 // {p}/instances/{i}
	idxSub          = 3 // parts[3] is the instance's sub-collection
)

// mapWire converts a slice of driver values to their wire form.
func mapWire[T any, W any](items []T, conv func(*T) W) []W {
	out := make([]W, 0, len(items))
	for i := range items {
		out = append(out, conv(&items[i]))
	}

	return out
}

// Handler serves Spanner admin requests against a spanner driver.
type Handler struct {
	db spdriver.Spanner

	// shared turns on the rules for a server that also mounts Cloud SQL; see
	// shared.go.
	shared bool

	iam gcpiam.Store
}

// New returns a Spanner admin handler backed by db.
func New(db spdriver.Spanner) *Handler { return &Handler{db: db, iam: resourceiam.New()} }

// SetIAMStore makes the handler keep instance and database policies in s, the
// store shared with the other GCP handlers.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// trimParts splits the path below the /v1/projects/ prefix into its segments.
func trimParts(urlPath string) []string {
	return strings.Split(strings.TrimPrefix(urlPath, pathPrefix), "/")
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the Spanner slice of /v1/projects/{p}/instances traffic while
// leaving Cloud SQL's untouched (see the package doc for the disambiguation).
func (h *Handler) claims(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, pathPrefix) {
		return false
	}

	parts := trimParts(r.URL.Path)

	const idxResource = 1
	if len(parts) <= idxResource {
		return false
	}

	// Instance configurations exist only on Spanner.
	if isConfigCollection(parts[idxResource]) {
		return true
	}

	if parts[idxResource] != segInstances || sharedpath.Yield(r, sharedpath.Spanner, sharedpath.SQLAdmin) {
		return false
	}

	if len(parts) == idxResource+1 {
		return h.matchesCollection(r, parts[0])
	}

	return h.matchesItem(r, parts)
}

// Routes declares the instance configurations and, shared with Cloud SQL, the
// instances.
func (h *Handler) Routes() []server.Route {
	return append(sharedpath.ProjectRoutes(sharedpath.Spanner, h.claims, segInstanceConfigs, segConfigOperations),
		sharedpath.ProjectInstances().Choose(sharedpath.Spanner, h.claims),
	)
}

// matchesItem claims an instance or sub-resource path only when this Spanner
// store owns the instance, so Cloud SQL's own instance traffic falls through.
func (h *Handler) matchesItem(r *http.Request, parts []string) bool {
	const idxInstanceID = 2

	instanceID, _, _ := strings.Cut(parts[idxInstanceID], ":")
	if instanceID == "" || (h.shared && !spannerShape(parts)) {
		return false
	}

	return h.db.OwnsInstance(instanceName(parts[0], instanceID)) ||
		(h.shared && (sharedpath.Is(r, sharedpath.Spanner) || spannerOnlySub(r, parts)))
}

func isConfigCollection(segment string) bool {
	return segment == segInstanceConfigs || segment == segConfigOperations
}

// matchesCollection decides /v1/projects/{p}/instances: a list is Spanner's
// unless it is shared with Cloud SQL (see shared.go), and a create POST is
// Spanner's only when the body carries the CreateInstanceRequest shape.
func (h *Handler) matchesCollection(r *http.Request, project string) bool {
	switch r.Method {
	case http.MethodGet:
		return h.matchesSharedList(r, project)
	case http.MethodPost:
		return bodyLooksLikeSpanner(r)
	default:
		return false
	}
}

// bodyLooksLikeSpanner reports whether a POST /instances body is a Spanner
// CreateInstanceRequest (has instanceId or instance) rather than a Cloud SQL
// DatabaseInstance. It reads and restores the body so a fall-through to Cloud SQL
// still sees the full request.
func bodyLooksLikeSpanner(r *http.Request) bool {
	if r.Body == nil {
		return false
	}

	raw, err := wire.PeekBody(r, maxBodyBytes)

	if err != nil {
		return false
	}

	var probe struct {
		InstanceID string          `json:"instanceId"`
		Instance   json.RawMessage `json:"instance"`
	}

	if json.Unmarshal(raw, &probe) != nil {
		return false
	}

	return probe.InstanceID != "" || len(probe.Instance) > 0
}

// ServeHTTP routes a matched Spanner request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := trimParts(r.URL.Path)

	const idxResource = 1
	if len(parts) <= idxResource {
		writeUnrecognized(w)
		return
	}

	switch {
	case isConfigCollection(parts[idxResource]):
		h.serveInstanceConfigs(w, r, parts)
	case parts[idxResource] != segInstances:
		writeUnrecognized(w)
	case len(parts) == partsCollection:
		h.serveInstanceCollection(w, r, parts[0])
	case len(parts) == partsItem:
		h.serveInstanceItem(w, r, instanceName(parts[0], parts[2]))
	default:
		h.serveInstanceSub(w, r, instanceName(parts[0], parts[2]), parts[idxSub], parts[idxSub+1:])
	}
}

// serveInstanceSub routes the collections below an instance.
func (h *Handler) serveInstanceSub(w http.ResponseWriter, r *http.Request, instance, sub string, rest []string) {
	switch {
	case sub == segDatabases:
		h.serveDatabases(w, r, instance, rest)
	case sub == segBackups:
		h.serveBackups(w, r, instance, rest)
	case sub == segOperations && len(rest) == 1:
		h.serveOperation(w, r)
	case len(rest) != 0:
		writeUnrecognized(w)
	default:
		h.serveInstanceLeaf(w, r, instance, sub)
	}
}

// serveInstanceLeaf routes the paths that end right after the instance's
// sub-collection.
func (h *Handler) serveInstanceLeaf(w http.ResponseWriter, r *http.Request, instance, sub string) {
	switch sub {
	case segOperations:
		h.listOperations(w, r, instance, ownOperations(instance))
	case segDatabaseOps:
		h.listOperations(w, r, instance, childOperations(instance, segDatabases))
	case segBackupOps:
		h.listOperations(w, r, instance, childOperations(instance, segBackups))
	case segPartitionOps:
		h.listPartitionOperations(w, r, instance)
	case segBackupsCopy:
		h.copyBackup(w, r, instance)
	case segDatabasesRestore:
		h.restoreDatabase(w, r, instance)
	default:
		writeUnrecognized(w)
	}
}

// itemOps are the calls one kind of item resource answers.
type itemOps struct {
	lookup             func(ctx context.Context, name string) error
	get, patch, remove func(w http.ResponseWriter, r *http.Request, name string)
}

// serveItem serves an instance, database or backup, including its IAM verbs.
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, name string, ops itemOps) {
	if resource, verb := gcpiam.SplitVerb(name); verb != "" {
		if err := ops.lookup(r.Context(), resource); err != nil {
			writeErr(w, err)
			return
		}

		gcpiam.Serve(w, r, verb, resource, h.iam)

		return
	}

	switch r.Method {
	case http.MethodGet:
		ops.get(w, r, name)
	case http.MethodPatch:
		ops.patch(w, r, name)
	case http.MethodDelete:
		ops.remove(w, r, name)
	default:
		writeMethodNotAllowed(w)
	}
}

// instanceName builds the full instance resource name.
func instanceName(project, instanceID string) string {
	return "projects/" + project + "/instances/" + instanceID
}

// writeOperation answers a mutating call with its finished operation.
func writeOperation(w http.ResponseWriter, op *spdriver.Operation, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireOperation(op))
}

// writeErr is gcprest.WriteCErr with the 400 real Spanner sends for
// FAILED_PRECONDITION.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "failedPrecondition", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}

func writeUnrecognized(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Spanner path")
}

func writeDataPlane(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "the Spanner data plane is not emulated")
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
}
