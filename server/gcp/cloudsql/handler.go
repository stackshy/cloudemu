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
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
}

// New returns a Cloud SQL handler backed by db.
func New(db rdsdriver.RelationalDB) *Handler { return &Handler{db: db} }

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

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts /v1/projects/{p}/{instances|tiers}/... and the
// equivalent /sql/v1beta4/projects/... paths (used by gcloud and the Terraform
// google provider), plus the project-less flags catalog on either surface.
// Other resource types under /v1/projects/ (locations, topics, subscriptions,
// databases) belong to Cloud Functions, Pub/Sub, or Firestore respectively and
// must fall through.
func (*Handler) claims(r *http.Request) bool {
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
	case resourceInstances, resourceTiers:
		return true
	}

	return false
}

// Routes declares the instances, shared with Cloud Spanner on v1, the tiers and
// the flags on every surface of the API.
func (h *Handler) Routes() []server.Route {
	return append(sharedpath.Routes(sharedpath.SQLAdmin, h.claims,
		pathFlags,
		pathFlagsBeta,
		pathPrefix+"{project}/"+resourceTiers+"/**",
		pathPrefixBeta+"{project}/"+resourceTiers+"/**",
		pathPrefixBeta+"{project}/"+resourceInstances+"/**",
		pathPrefixBare+"{project}/"+resourceTiers+"/**",
		pathPrefixBare+"{project}/"+resourceInstances+"/**",
	),
		sharedpath.ProjectInstances().Choose(sharedpath.SQLAdmin, h.claims),
	)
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

	r = r.WithContext(scope.WithProject(r.Context(), p.project))

	switch p.resource {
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

func writeMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}
