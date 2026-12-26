package gcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	// auditLogID is the log real Cloud Audit Logs writes Admin Activity
	// entries to.
	auditLogID = "cloudaudit.googleapis.com%2Factivity"
	// defaultAuditPrincipal is the caller recorded when a request carries no
	// identity the emulator can attribute (auth is accepted but not verified).
	defaultAuditPrincipal = "cloudemu@localhost"

	auditLoggingService = "logging"
	verbCreate          = "create"
	verbInsert          = "insert"
	verbDelete          = "delete"
	verbUpdate          = "update"
	verbPatch           = "patch"
	computeService      = "compute"
	storageService      = "storage"
	projectsSegment     = "projects"
	labelProject        = "project_id"
	labelService        = "service"
	keyCode             = "code"
	keyMessage          = "message"
	auditedResource     = "audited_resource"
	subresourceACL      = "acl"

	// maxAuditBody bounds how much of a request body is read.
	maxAuditBody = 1 << 16
)

// auditCall is what a request does, as an audit entry records it.
type auditCall struct {
	project, service, method, resource string
	resourceType                       string
	labels                             map[string]string
}

// auditor writes Cloud Audit Log Admin Activity entries for served requests.
type auditor struct {
	logs           logdriver.GCPLogging
	defaultProject string
	clock          config.Clock
	// buckets resolves the project of a Cloud Storage bucket; nil when the
	// storage backend cannot.
	buckets bucketProjects
}

type bucketProjects interface {
	BucketProject(ctx context.Context, name string) (string, error)
}

// serve runs a request and records it when it is an Admin Activity. The call
// is described before the handler runs, while a resource it deletes exists.
func (a *auditor) serve(h server.Handler, w http.ResponseWriter, r *http.Request) {
	call, ok := a.describe(h, r)
	if !ok {
		h.ServeHTTP(w, r)
		return
	}

	rec := &auditRecorder{ResponseWriter: w, status: http.StatusOK}
	h.ServeHTTP(rec, r)
	a.record(&call, rec)
}

// describe names the audited call. ok is false for reads and data access,
// which Admin Activity logs do not hold, and for log traffic. A batch request
// is no activity either: each of its calls is served, and recorded, on its own.
func (a *auditor) describe(h server.Handler, r *http.Request) (auditCall, bool) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions ||
		r.URL.Path == computeBatchPath || isLoggingOperation(r.URL.Path) || isReadVerb(customVerb(r.URL.Path)) {
		return auditCall{}, false
	}

	service := auditService(h, r.URL.Path)
	if service == storageService {
		return a.describeStorage(r)
	}

	path, _ := splitVerb(r.URL.Path)

	project := projectctx.FromPath(path)
	if project == "" {
		project = r.URL.Query().Get("project")
	}

	method := auditMethodName(service, r)

	return auditCall{
		project: project, service: service, method: method, resource: auditResourceName(service, r),
		resourceType: auditedResource,
		labels:       map[string]string{labelService: service + ".googleapis.com", "method": method},
	}, true
}

func (a *auditor) record(call *auditCall, rec *auditRecorder) {
	project := call.project
	if project == "" {
		project = a.defaultProject
	}

	serviceName := call.service + ".googleapis.com"
	payload := map[string]any{
		"@type":              "type.googleapis.com/google.cloud.audit.AuditLog",
		"serviceName":        serviceName,
		"methodName":         call.method,
		"resourceName":       call.resource,
		"authenticationInfo": map[string]any{"principalEmail": defaultAuditPrincipal},
	}

	severity := "NOTICE"
	if rec.status >= http.StatusBadRequest {
		severity, payload["status"] = "ERROR", rec.rpcStatus()
	}

	call.labels[labelProject] = project

	_ = a.logs.WriteEntries(context.Background(), &logdriver.WriteEntriesRequest{
		Entries: []logdriver.GCPLogEntry{{
			LogName:      "projects/" + project + "/logs/" + auditLogID,
			Severity:     severity,
			Timestamp:    a.clock.Now().UTC(),
			Resource:     &logdriver.MonitoredResource{Type: call.resourceType, Labels: call.labels},
			ProtoPayload: payload,
		}},
	})
}

// auditRecorder keeps the status of a response and the error its handler
// noted. It leaves Write to the underlying writer.
type auditRecorder struct {
	http.ResponseWriter
	status          int
	errName, errMsg string
}

func (a *auditRecorder) WriteHeader(status int) {
	a.status = status
	a.ResponseWriter.WriteHeader(status)
}

// NoteError implements gcprest.ErrorNoter.
func (a *auditRecorder) NoteError(status, message string) {
	a.errName, a.errMsg = status, message
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (a *auditRecorder) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// Flush keeps streaming handlers working through the recorder.
func (a *auditRecorder) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// rpcStatus is the google.rpc.Status of a failed response. A handler that did
// not note its error leaves the message empty and the code follows the HTTP
// status.
func (a *auditRecorder) rpcStatus() map[string]any {
	return map[string]any{keyCode: rpcCode(a.status, a.errName), keyMessage: a.errMsg}
}

// rpcCode is the google.rpc.Code of a failure, preferring the canonical name
// the body carries over the HTTP status.
func rpcCode(httpStatus int, name string) int {
	const (
		invalidArgument, notFound, alreadyExists, permissionDenied = 3, 5, 6, 7
		resourceExhausted, failedPrecondition, aborted             = 8, 9, 10
		unimplemented, internal, unavailable, unauthenticated      = 12, 13, 14, 16
	)

	byName := map[string]int{
		"INVALID_ARGUMENT": invalidArgument, "NOT_FOUND": notFound, "ALREADY_EXISTS": alreadyExists,
		"PERMISSION_DENIED": permissionDenied, "FAILED_PRECONDITION": failedPrecondition, "ABORTED": aborted,
	}
	if code, ok := byName[name]; ok {
		return code
	}

	byStatus := map[int]int{
		http.StatusBadRequest: invalidArgument, http.StatusUnauthorized: unauthenticated,
		http.StatusForbidden: permissionDenied, http.StatusNotFound: notFound,
		http.StatusConflict: alreadyExists, http.StatusPreconditionFailed: failedPrecondition,
		http.StatusTooManyRequests: resourceExhausted, http.StatusNotImplemented: unimplemented,
		http.StatusServiceUnavailable: unavailable,
	}
	if code, ok := byStatus[httpStatus]; ok {
		return code
	}

	return internal
}

// isLoggingOperation reports whether a path writes, reads or deletes logs,
// which must not be audit recorded.
func isLoggingOperation(path string) bool {
	return strings.Contains(path, "/entries:") || strings.Contains(path, "/logs")
}

// splitVerb cuts a trailing custom method off a path: "/v1/projects/p:x" is
// ("/v1/projects/p", "x").
func splitVerb(path string) (resource, verb string) {
	i := strings.LastIndexByte(path, ':')
	if i < 0 || i < strings.LastIndexByte(path, '/') {
		return path, ""
	}

	return path[:i], path[i+1:]
}

func customVerb(path string) string {
	_, verb := splitVerb(path)

	return verb
}

// isReadVerb reports whether a custom method only reads or moves data, which
// real GCP records as Data Access rather than Admin Activity.
func isReadVerb(verb string) bool {
	for _, p := range []string{
		"get", "list", "search", "test", "batchGet", "lookup", "query", "runQuery", "runAggregationQuery",
		"partitionQuery", "access", "publish", "pull", "acknowledge", "modifyAckDeadline", "encrypt", "decrypt",
	} {
		if strings.HasPrefix(verb, p) {
			return true
		}
	}

	return false
}

// auditServiceNames maps a handler package to the API name of its audit logs
// where the two differ.
func auditServiceNames() map[string]string {
	return map[string]string{
		"cloudlogging": auditLoggingService, "vpc": computeService, "loadbalancer": computeService,
		"gcs": storageService, "kms": "cloudkms", "memorystore": "redis", "gke": "container",
		"cloudrun": "run", "clouddns": "dns", "scheduler": "cloudscheduler",
		"resourcemanager": "cloudresourcemanager", "bigtable": "bigtableadmin",
	}
}

// auditService names the API that served the request, from the handler's
// package, falling back to the path prefix.
func auditService(h server.Handler, path string) string {
	if t := reflect.TypeOf(h); t != nil && t.Kind() == reflect.Pointer {
		if pkg, ok := strings.CutPrefix(t.Elem().PkgPath(), "github.com/stackshy/cloudemu/v2/server/gcp/"); ok {
			if name, found := auditServiceNames()[pkg]; found {
				return name
			}

			return pkg
		}
	}

	first, _, _ := strings.Cut(strings.Trim(path, "/"), "/")

	return strings.TrimSuffix(first, ".googleapis.com")
}

// resourceSegments are the path segments from "projects" on, or the whole path
// after the version for APIs without a project in it.
func resourceSegments(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if p == projectsSegment {
			return parts[i:]
		}
	}

	for i, p := range parts {
		if len(p) > 1 && p[0] == 'v' && p[1] >= '0' && p[1] <= '9' {
			return parts[i+1:]
		}
	}

	return parts
}

// auditResourceName is the schemeless resource name, with the new id of a
// create that names it in the query.
func auditResourceName(service string, r *http.Request) string {
	path, _ := splitVerb(r.URL.Path)

	segs := resourceSegments(path)
	if service == computeService && r.Method == http.MethodPost && len(segs) > 1 && isComputeVerb(segs[len(segs)-1]) {
		segs = segs[:len(segs)-1]
	}

	name := strings.Join(segs, "/")

	if r.Method == http.MethodPost {
		for key, v := range r.URL.Query() {
			if strings.HasSuffix(key, "Id") && len(v) > 0 && v[0] != "" {
				return name + "/" + v[0]
			}
		}
	}

	return name
}

// auditMethodName is "{service}.{collection}.{verb}", for example
// cloudsql.instances.create.
func auditMethodName(service string, r *http.Request) string {
	path, action := splitVerb(r.URL.Path)
	segs := resourceSegments(path)

	verb := auditVerb(service, r.Method)
	if action != "" {
		verb = action
	}

	// A compute custom verb trails the instance it acts on.
	if service == computeService && r.Method == http.MethodPost && len(segs) > 1 && isComputeVerb(segs[len(segs)-1]) {
		verb, segs = segs[len(segs)-1], segs[:len(segs)-1]
	}

	name := service + "." + auditCollection(segs) + "." + verb
	if service == computeService {
		return "v1." + name
	}

	return name
}

// auditCollection is the last collection segment of a resource path.
func auditCollection(segs []string) string {
	collection := ""

	for i := 0; i < len(segs); i += 2 {
		switch segs[i] {
		case projectsSegment, "locations", "regions", "zones":
			if i+2 < len(segs) {
				continue
			}
		case "global":
			i--
			continue
		}

		collection = segs[i]
	}

	return collection
}

// isComputeVerb reports whether a path segment is a custom method such as stop
// or setLabels, and not a collection such as addresses.
func isComputeVerb(s string) bool {
	for _, p := range []string{"start", "stop", "reset", "suspend", "resume", "set", "add", "remove", "attach", "detach", "resize"} {
		if rest, ok := strings.CutPrefix(s, p); ok && (rest == "" || rest[0] >= 'A' && rest[0] <= 'Z') {
			return true
		}
	}

	return false
}

func auditVerb(service, method string) string {
	switch {
	case method == http.MethodDelete:
		return verbDelete
	case method == http.MethodPatch:
		return verbPatch
	case method == http.MethodPut && service != "pubsub":
		return verbUpdate
	case service == computeService:
		return verbInsert
	default:
		return verbCreate
	}
}

// peekJSONName reads the "name" of a request body and puts the body back.
func peekJSONName(r *http.Request) string {
	if r.Body == nil {
		return ""
	}

	head, err := io.ReadAll(io.LimitReader(r.Body, maxAuditBody))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}

	var body struct {
		Name string `json:"name"`
	}

	if err != nil || json.Unmarshal(head, &body) != nil {
		return ""
	}

	return body.Name
}
