// Package cloudsql implements the GCP Cloud SQL Admin REST API as a
// server.Handler. Real google.golang.org/api/sqladmin/v1 clients configured
// with a custom endpoint hit this handler the same way they hit
// sqladmin.googleapis.com.
//
// MVP coverage:
//
//	POST   /v1/projects/{p}/instances                            : Insert
//	GET    /v1/projects/{p}/instances                            : List
//	GET    /v1/projects/{p}/instances/{i}                        : Get
//	PATCH  /v1/projects/{p}/instances/{i}                        : Patch
//	PUT    /v1/projects/{p}/instances/{i}                        : Update
//	DELETE /v1/projects/{p}/instances/{i}                        : Delete
//	POST   /v1/projects/{p}/instances/{i}/restart                : Restart
//	POST   /v1/projects/{p}/instances/{i}/restoreBackup          : Restore from backup
//	POST   /v1/projects/{p}/instances/{i}/backupRuns             : Create backup run
//	GET    /v1/projects/{p}/instances/{i}/backupRuns             : List backup runs
//	GET    /v1/projects/{p}/instances/{i}/backupRuns/{id}        : Get backup run
//	DELETE /v1/projects/{p}/instances/{i}/backupRuns/{id}        : Delete backup run
//	GET    /v1/projects/{p}/instances/{i}/connectSettings       : Connect settings
//	GET    /v1/projects/{p}/instances/{i}/listServerCas         : List server CAs
//	GET    /v1/projects/{p}/operations/{op}                   : Poll operation (recorded record, 404 if unknown)
//
// All mutating endpoints return Operation envelopes with status=DONE so SDK
// pollers terminate on the first response. Start/Stop are emulated via
// Patch with settings.activationPolicy=ALWAYS|NEVER, matching real Cloud SQL.
//
// The /v1/projects/ prefix is shared with Cloud Functions, Pub/Sub, and
// Firestore. Matches narrows by the third path segment so dispatch stays
// unambiguous: it only claims "instances" or "operations"; anything else
// (locations, topics, subscriptions, databases) falls through.
package cloudsql

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	pathPrefix      = "/v1/projects/"
	pathFlags       = "/v1/flags"
	contentTypeJSON = "application/json"
	maxBodyBytes    = 1 << 20

	// pathPrefixBeta / pathFlagsBeta are the sql/v1beta4 REST paths. The Go
	// sqladmin/v1 client hits /v1/projects/..., but gcloud and the Terraform
	// google provider (via the embedded sqladmin client) hit
	// /sql/v1beta4/projects/.... Real Cloud SQL serves both surfaces, so the
	// handler must accept either prefix or every gcloud/Terraform request gets a
	// 501 and google_sql_database_instance can never be created.
	pathPrefixBeta = "/sql/v1beta4/projects/"
	pathFlagsBeta  = "/sql/v1beta4/flags"

	// pathPrefixBare is the version-less /projects/ prefix. When a single
	// sql_custom_endpoint (http://host:port/) is pointed at the emulator, the
	// Terraform google provider's handwritten instance/user client prepends
	// sql/v1beta4/ (→ pathPrefixBeta) while its generated google_sql_database /
	// google_sql_user resources append projects/... straight onto the endpoint
	// (→ this bare prefix). Accepting it lets one endpoint drive the full
	// instance + database + user lifecycle. It is narrowed to the Cloud SQL
	// resource segments (instances/operations/tiers), and cloudsql registers
	// ahead of the greedy /v1/projects/ Firestore handler, so it never steals
	// another service's traffic.
	pathPrefixBare = "/projects/"

	resourceInstances  = "instances"
	resourceOperations = "operations"
	resourceBackupRuns = "backupRuns"
	resourceDatabases  = "databases"
	resourceUsers      = "users"
	resourceSslCerts   = "sslCerts"
	resourceTiers      = "tiers"
)

// isSubResource reports whether seg is an instance-scoped sub-collection; any
// other trailing segment is treated as an action (restart, clone, …).
func isSubResource(seg string) bool {
	switch seg {
	case resourceBackupRuns, resourceDatabases, resourceUsers, resourceSslCerts:
		return true
	default:
		return false
	}
}

// Handler serves Cloud SQL Admin REST requests against a relationaldb driver.
type Handler struct {
	db rdsdriver.RelationalDB

	// mu guards ops and opSeq. Mutating endpoints complete inline (status=DONE)
	// and record the resulting Operation here so a later Operations.Get returns
	// the real CREATE/UPDATE/DELETE record, pointing at the affected resource,
	// rather than a synthetic stand-in.
	mu  sync.RWMutex
	ops map[string]operation
	// opSeq makes every recorded operation name unique. Several call sites build
	// their base name from a fixed action tag or an instance/resource id (e.g.
	// "patch-{instance}", or the globally-shared "insert-db"/"clone"/"promote"),
	// so two calls of the same kind, even against different instances, would
	// otherwise collide on the same map key and silently overwrite each other's
	// Operation record. Real Cloud SQL always hands back a distinct operation
	// name per call.
	opSeq int64
}

// New returns a Cloud SQL handler backed by db.
func New(db rdsdriver.RelationalDB) *Handler {
	return &Handler{
		db:  db,
		ops: make(map[string]operation),
	}
}

// buildOp builds the DONE operation for a finished mutation and records it
// under a unique name, so a later Operations.Get serves this exact record
// instead of whatever the next same-kind call overwrote it with. It returns
// the operation for callers that embed it in a larger response (e.g.
// sslCerts.insert).
func (h *Handler) buildOp(project, name, opType, resourceType, target string) operation {
	h.mu.Lock()
	h.opSeq++
	uniqueName := name + "-" + strconv.FormatInt(h.opSeq, 10)
	op := doneOperationWithTarget(project, uniqueName, opType, resourceType, target)
	h.ops[uniqueName] = op
	h.mu.Unlock()

	return op
}

// completeOp records the mutation's operation and writes it as the LRO response.
func (h *Handler) completeOp(w http.ResponseWriter, project, name, opType, resourceType, target string) {
	writeJSON(w, http.StatusOK, h.buildOp(project, name, opType, resourceType, target))
}

// isFlagsPath reports whether urlPath is the project-less flags catalog on
// either the v1 or v1beta4 surface.
func isFlagsPath(urlPath string) bool {
	return urlPath == pathFlags || urlPath == pathFlagsBeta
}

// trimProjectsPrefix strips the /v1/projects/ or /sql/v1beta4/projects/ prefix,
// returning the "{project}/{resource}/..." remainder. ok is false when urlPath
// carries neither prefix.
func trimProjectsPrefix(urlPath string) (string, bool) {
	for _, pfx := range [...]string{pathPrefix, pathPrefixBeta, pathPrefixBare} {
		if rest, ok := strings.CutPrefix(urlPath, pfx); ok {
			return rest, true
		}
	}

	return "", false
}

// Matches accepts /v1/projects/{p}/{instances|operations|tiers}/... and the
// equivalent /sql/v1beta4/projects/... paths (used by gcloud and the Terraform
// google provider), plus the project-less flags catalog on either surface.
// Other resource types under /v1/projects/ (locations, topics, subscriptions,
// databases) belong to Cloud Functions, Pub/Sub, or Firestore respectively and
// must fall through.
func (*Handler) Matches(r *http.Request) bool {
	if isFlagsPath(r.URL.Path) {
		return true
	}

	rest, ok := trimProjectsPrefix(r.URL.Path)
	if !ok {
		return false
	}

	parts := strings.Split(rest, "/")

	const idxResource = 1

	if len(parts) <= idxResource {
		return false
	}

	switch parts[idxResource] {
	case resourceInstances, resourceOperations, resourceTiers:
		return true
	}

	return false
}

// path components parsed out of the URL.
//
//	/v1/projects/{p}/instances
//	/v1/projects/{p}/instances/{i}
//	/v1/projects/{p}/instances/{i}/{action}
//	/v1/projects/{p}/instances/{i}/backupRuns[/{id}]
//	/v1/projects/{p}/operations/{op}
type sqlPath struct {
	project     string
	resource    string // "instances" or "operations"
	name        string // instance or operation name; empty for collection
	subResource string // "backupRuns" when resource is instances and a sub-collection
	subName     string // backup run id
	action      string // "restart", "restoreBackup", etc.
}

// parsePath splits the URL into our parts struct. Returns ok=false if the
// path is malformed.
func parsePath(urlPath string) (sqlPath, bool) {
	const (
		minParts       = 2
		idxName        = 2
		idxSubResource = 3
		idxSubName     = 4
	)

	rest, ok := trimProjectsPrefix(urlPath)
	if !ok {
		return sqlPath{}, false
	}

	parts := strings.Split(rest, "/")
	if len(parts) < minParts {
		return sqlPath{}, false
	}

	out := sqlPath{project: parts[0], resource: parts[1]}

	if len(parts) > idxName {
		out.name = parts[idxName]
	}

	if len(parts) > idxSubResource {
		// {action} OR {subResource}
		seg := parts[idxSubResource]
		if isSubResource(seg) {
			out.subResource = seg
		} else {
			out.action = seg
		}
	}

	if len(parts) > idxSubName && out.subResource != "" {
		out.subName = parts[idxSubName]
	}

	return out, true
}

// ServeHTTP routes the parsed path to the matching operation.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The flags catalog is project-less, so it bypasses the project path parser.
	if isFlagsPath(r.URL.Path) {
		serveFlags(w, r)
		return
	}

	p, ok := parsePath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "malformed path")
		return
	}

	r = r.WithContext(projectctx.WithProject(r.Context(), p.project))

	switch p.resource {
	case resourceOperations:
		h.serveOperation(w, r, &p)
	case resourceInstances:
		h.serveInstancesRoute(w, r, &p)
	case resourceTiers:
		serveTiers(w, r, &p)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported resource: "+p.resource)
	}
}

func (h *Handler) serveInstancesRoute(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	// Instance-scoped sub-collections.
	switch p.subResource {
	case resourceBackupRuns:
		h.serveBackupRunsRoute(w, r, p)
		return
	case resourceDatabases:
		h.serveDatabasesRoute(w, r, p)
		return
	case resourceUsers:
		h.serveUsersRoute(w, r, p)
		return
	case resourceSslCerts:
		h.serveSslCertsRoute(w, r, p)
		return
	}

	// Action on an instance: restart, restoreBackup, clone, failover, replicas.
	if p.action != "" {
		h.serveInstanceAction(w, r, p)
		return
	}

	// Single instance.
	if p.name != "" {
		h.serveInstance(w, r, p)
		return
	}

	// Collection.
	h.serveInstanceCollection(w, r, p)
}

func (h *Handler) serveInstanceCollection(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	switch r.Method {
	case http.MethodPost:
		h.insertInstance(w, r, p)
	case http.MethodGet:
		h.listInstances(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveInstance(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	switch r.Method {
	case http.MethodGet:
		h.getInstance(w, r, p)
	case http.MethodPatch:
		h.patchInstance(w, r, p, false)
	case http.MethodPut:
		h.patchInstance(w, r, p, true)
	case http.MethodDelete:
		h.deleteInstance(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveInstanceAction(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	switch p.action {
	case "connectSettings":
		h.getConnectSettings(w, r, p)
		return
	case "listServerCas":
		h.listServerCas(w, r, p)
		return
	}

	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	switch p.action {
	case "restart":
		h.restartInstance(w, r, p)
	case "restoreBackup":
		h.restoreInstance(w, r, p)
	case "clone":
		h.cloneInstance(w, r, p)
	case "failover":
		h.failoverInstance(w, r, p)
	case "promoteReplica":
		h.promoteReplica(w, r, p)
	case "startReplica":
		h.startReplica(w, r, p)
	case "stopReplica":
		h.stopReplica(w, r, p)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported action: "+p.action)
	}
}

func (h *Handler) serveBackupRunsRoute(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	if p.subName == "" {
		switch r.Method {
		case http.MethodPost:
			h.insertBackupRun(w, r, p)
		case http.MethodGet:
			h.listBackupRuns(w, r, p)
		default:
			writeMethodNotAllowed(w)
		}

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getBackupRun(w, r, p)
	case http.MethodDelete:
		h.deleteBackupRun(w, r, p)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	if p.name == "" {
		h.listOperations(w, r, p)
		return
	}

	h.mu.RLock()
	op, ok := h.ops[p.name]
	h.mu.RUnlock()

	// Real Cloud SQL returns 404 for an unknown operation, or one of another
	// project, rather than a synthetic DONE, so pollers surface a genuinely
	// missing op.
	if !ok || op.TargetProject != p.project {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "operation not found: "+p.name)
		return
	}

	writeJSON(w, http.StatusOK, op)
}

// listOperations serves GET /v1/projects/{p}/operations, the operations.list
// verb. Real Cloud SQL scopes the collection to the project and, when an
// "instance" query parameter is given, to that instance's operations only,
// returned in reverse-chronological order.
func (h *Handler) listOperations(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	instance := r.URL.Query().Get("instance")

	h.mu.RLock()
	ops := make([]operation, 0, len(h.ops))

	//nolint:gocritic // map values are sized for accuracy; copy is unavoidable when materializing the result slice.
	for _, op := range h.ops {
		ops = append(ops, op)
	}

	h.mu.RUnlock()

	out := make([]operation, 0, len(ops))

	for i := range ops {
		op := &ops[i]

		if op.TargetProject != p.project {
			continue
		}

		if instance != "" && operationInstance(op) != instance {
			continue
		}

		out = append(out, *op)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].InsertTime != out[j].InsertTime {
			return out[i].InsertTime > out[j].InsertTime
		}

		return out[i].Name > out[j].Name
	})

	writeJSON(w, http.StatusOK, operationsList{Kind: "sql#operationsList", Items: out})
}

// operationInstance extracts the instance name an operation's targetLink
// refers to (e.g. ".../instances/foo" or ".../instances/foo/backupRuns/123"
// both yield "foo"), or "" when the operation doesn't target an
// instance-scoped resource.
func operationInstance(op *operation) string {
	prefix := selfLinkBase + op.TargetProject + "/instances/"

	if !strings.HasPrefix(op.TargetLink, prefix) {
		return ""
	}

	rest := strings.TrimPrefix(op.TargetLink, prefix)
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i]
	}

	return rest
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}
