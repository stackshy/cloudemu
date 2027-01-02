package gcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// auditLogName is the log real Cloud Audit Logs writes the Admin Activity
// entries of a project to.
func auditLogName(project string) string {
	return "projects/" + project + "/logs/cloudaudit.googleapis.com%2Factivity"
}

const (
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
	labelMethod         = "method"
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

// describe names the audited call. ok is false for reads and data access,
// which Admin Activity logs do not hold, and for log traffic. A batch request
// is no activity either: each of its calls is served, and recorded, on its own.
func (a *auditor) describe(h server.Handler, r *http.Request) (auditCall, bool) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions ||
		r.URL.Path == computeBatchPath || isLoggingOperation(r.URL.Path) || isReadVerb(customVerb(r.URL.Path)) {
		return auditCall{}, false
	}

	service := auditService(h, r.URL.Path)
	if call, ok := server.GRPCCallOf(r); ok {
		return describeGRPC(service, call)
	}

	if service == storageService {
		return a.describeStorage(r)
	}

	path, _ := splitVerb(r.URL.Path)

	project := scope.FromPath(path)
	if project == "" {
		project = r.URL.Query().Get("project")
	}

	method := auditMethodName(service, r)

	return auditCall{
		project: project, service: service, method: method, resource: auditResourceName(service, r),
		resourceType: auditedResource,
		labels:       map[string]string{labelService: service + ".googleapis.com", labelMethod: method},
	}, true
}

// describeGRPC names a gRPC call the way its API does in the audit log:
// google.bigtable.admin.v2.BigtableTableAdmin.CreateTable.
// https://cloud.google.com/bigtable/docs/audit-logging
func describeGRPC(service string, call server.GRPCCall) (auditCall, bool) {
	for _, read := range []string{"Get", "List", "Check", "Test", "Generate"} {
		if strings.HasPrefix(call.Method, read) {
			return auditCall{}, false
		}
	}

	method := call.Service + "." + call.Method

	return auditCall{
		project: scope.FromPath(call.Resource), service: service, method: method, resource: call.Resource,
		resourceType: auditedResource,
		labels:       map[string]string{labelService: service + ".googleapis.com", labelMethod: method},
	}, true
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

		if pkg, ok := strings.CutPrefix(t.Elem().PkgPath(), "github.com/stackshy/cloudemu/v2/server/grpc/"); ok {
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
